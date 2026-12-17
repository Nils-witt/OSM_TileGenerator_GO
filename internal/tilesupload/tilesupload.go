// Package tilesupload uploads a tile archive to a TMD tile server
// (tmd-tiles) as a new version of a map, through the server's resumable
// upload: the archive goes in chunks, an interrupted upload resumes where
// the server's data ends, and the version goes live only once the server
// has the whole archive and its checksum matches.
//
// An unfinished upload is recorded in a state file, so a later run of the
// same archive to the same map resumes it. The server deletes an upload 24
// hours after it started, finished or not.
package tilesupload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"
)

const (
	// DefaultChunkSize balances the cost of resending a chunk against the
	// overhead of a request per chunk.
	DefaultChunkSize = 16 << 20
	// MaxChunkSize is the largest chunk the tile server accepts.
	MaxChunkSize = 32 << 20

	defaultAttempts = 8
	defaultBackoff  = time.Second
	maxBackoff      = time.Minute
	// defaultBusyWait and maxBusyTime cover a completion the server is still
	// running after our request gave up on its answer: it holds the upload
	// for at most an hour.
	defaultBusyWait = 30 * time.Second
	maxBusyTime     = 70 * time.Minute
	// requestTimeout bounds one request, a chunk over a slow link included.
	requestTimeout = 10 * time.Minute
)

// ErrUploadGone reports an upload the server no longer has: it expired, or
// its data was lost. The state file is removed, so the next run starts a new
// upload.
var ErrUploadGone = errors.New("the server no longer has this upload; run again to start over")

// Options configure Upload. Server, MapID, Token, ArchivePath and StatePath
// are required.
type Options struct {
	// Server is the tile server's base URL, e.g. https://tiles.example.com.
	Server string
	// MapID is the UUID of the map that gets the new version.
	MapID string
	// Token is a bearer token allowed to upload versions of the map, e.g. an
	// API token (tmd_tiles_api_…).
	Token       string
	ArchivePath string
	StatePath   string
	// ChunkSize defaults to DefaultChunkSize and must not exceed
	// MaxChunkSize.
	ChunkSize int64
	// HTTPClient defaults to a client with a timeout of 10 minutes per
	// request.
	HTTPClient *http.Client
	Logger     *slog.Logger
	// Attempts is how many failures in a row Upload tolerates (default 8);
	// Backoff is the first wait between them (default 1s), doubled each time
	// up to a minute. BusyWait is the wait while the server is still
	// completing an earlier attempt (default 30s). Tests shorten them.
	Attempts int
	Backoff  time.Duration
	BusyWait time.Duration
}

// Upload sends the archive and returns the map version it became.
func Upload(ctx context.Context, opts Options) (string, error) {
	u, err := newUploader(opts)
	if err != nil {
		return "", err
	}

	size, digest, err := hashFile(opts.ArchivePath)
	if err != nil {
		return "", err
	}

	if size == 0 {
		return "", fmt.Errorf("archive %s is empty", opts.ArchivePath)
	}

	uploadID, offset, err := u.start(ctx, size, digest)
	if err != nil {
		return "", err
	}

	version, err := u.sendAndFinish(ctx, uploadID, offset, size)
	if err != nil {
		return "", err
	}

	if err := removeState(opts.StatePath); err != nil {
		u.log.WarnContext(ctx, "upload done, but its state file is left", "error", err)
	}

	return version, nil
}

type uploader struct {
	c        client
	opts     Options
	log      *slog.Logger
	failures int
}

func newUploader(opts Options) (*uploader, error) {
	server, err := url.Parse(opts.Server)
	if err != nil || (server.Scheme != "http" && server.Scheme != "https") || server.Host == "" {
		return nil, fmt.Errorf("server must be an http or https URL, got %q", opts.Server)
	}

	switch {
	case opts.MapID == "":
		return nil, errors.New("no map id")
	case opts.Token == "":
		return nil, errors.New("no token")
	case opts.ChunkSize < 0 || opts.ChunkSize > MaxChunkSize:
		return nil, fmt.Errorf("chunk size must be between 1 and %d bytes", MaxChunkSize)
	}

	opts.ChunkSize = cmpOr(opts.ChunkSize, DefaultChunkSize)
	opts.Attempts = cmpOr(opts.Attempts, defaultAttempts)
	opts.Backoff = cmpOr(opts.Backoff, defaultBackoff)
	opts.BusyWait = cmpOr(opts.BusyWait, defaultBusyWait)

	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: requestTimeout}
	}

	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}

	return &uploader{
		c:    client{http: opts.HTTPClient, server: server, token: opts.Token, mapID: opts.MapID},
		opts: opts,
		log:  opts.Logger,
	}, nil
}

// start resumes the upload in the state file if it is of this archive and
// the server still has it, or else starts a new one. It returns the upload
// and where its data ends.
func (u *uploader) start(ctx context.Context, size int64, digest string) (string, int64, error) {
	if st := loadState(u.opts.StatePath); st.resumes(u.opts.Server, u.opts.MapID, size, digest) {
		offset, err := retry(ctx, u, func() (int64, error) { return u.c.offset(ctx, st.UploadID) })

		switch {
		case err == nil:
			u.log.InfoContext(ctx, "resuming upload", "upload_id", st.UploadID, "offset", offset, "size", size)
			return st.UploadID, offset, nil
		case errors.Is(err, errGone), errors.Is(err, errNotFound):
			u.log.InfoContext(ctx, "earlier upload is gone; starting over", "upload_id", st.UploadID)
		default:
			return "", 0, err
		}
	}

	s, err := retry(ctx, u, func() (session, error) { return u.c.create(ctx, size, digest) })
	if err != nil {
		return "", 0, fmt.Errorf("start upload: %w", err)
	}

	err = saveState(u.opts.StatePath, state{
		Server: u.opts.Server, MapID: u.opts.MapID, UploadID: s.ID, Size: size, SHA256: digest,
	})
	if err != nil {
		return "", 0, err
	}

	u.log.InfoContext(ctx, "started upload", "upload_id", s.ID, "size", size)

	return s.ID, s.Offset, nil
}

// sendAndFinish sends the archive from offset on and completes the upload.
// If the server holds less than the whole archive when asked to complete it
// (data written after a crash that its fsync never covered), the rest goes
// again, a few times at most.
func (u *uploader) sendAndFinish(ctx context.Context, uploadID string, offset, size int64) (string, error) {
	const maxRounds = 3

	for round := 1; ; round++ {
		u.failures = 0

		if err := u.sendAll(ctx, uploadID, offset, size); err != nil {
			return "", err
		}

		u.failures = 0

		version, err := u.finish(ctx, uploadID)

		oe, short := errors.AsType[*offsetError](err)
		if !short || round == maxRounds {
			return version, err
		}

		u.log.WarnContext(ctx, "the server is missing data; sending it again", "offset", oe.offset, "size", size)
		offset = oe.offset
	}
}

// sendAll sends the archive from offset on, one chunk at a time. After a
// failure it asks the server where its data ends and goes on from there.
func (u *uploader) sendAll(ctx context.Context, uploadID string, offset, size int64) error {
	f, err := os.Open(u.opts.ArchivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}

	defer func() { _ = f.Close() }()

	buf := make([]byte, u.opts.ChunkSize)

	for offset < size {
		chunk := buf[:min(u.opts.ChunkSize, size-offset)]
		if _, err := f.ReadAt(chunk, offset); err != nil {
			return fmt.Errorf("read archive: %w", err)
		}

		next, err := u.c.sendChunk(ctx, uploadID, offset, chunk)

		offset, err = u.afterChunk(ctx, uploadID, offset, next, err)
		if err != nil {
			return err
		}

		if offset > size {
			return fmt.Errorf("server holds %d bytes of a %d byte archive", offset, size)
		}

		u.log.InfoContext(ctx, "uploading", "sent", offset, "size", size, "percent", offset*100/size)
	}

	return nil
}

// afterChunk returns where to send from after a chunk at offset got next or
// err.
func (u *uploader) afterChunk(ctx context.Context, uploadID string, offset, next int64, err error) (int64, error) {
	if err == nil {
		u.failures = 0
		return next, nil
	}

	// A chunk the server stored though its answer was lost, most often.
	if oe, ok := errors.AsType[*offsetError](err); ok && oe.offset != offset {
		return oe.offset, nil
	}

	if errors.Is(err, errGone) || errors.Is(err, errNotFound) {
		return 0, u.gone(err)
	}

	if !retryable(err) {
		return 0, fmt.Errorf("send chunk: %w", err)
	}

	if err := u.wait(ctx, err); err != nil {
		return 0, err
	}

	offset, err = retry(ctx, u, func() (int64, error) { return u.c.offset(ctx, uploadID) })
	if errors.Is(err, errGone) || errors.Is(err, errNotFound) {
		return 0, u.gone(err)
	}

	return offset, err
}

// finish completes the upload. If a completion's answer was lost, the server
// may still be running it, or have finished it and deleted the upload; then
// the map's current version is the one it made.
func (u *uploader) finish(ctx context.Context, uploadID string) (string, error) {
	answerLost := false
	busySince := time.Time{}

	for {
		version, err := u.c.complete(ctx, uploadID)

		switch {
		case err == nil:
			return version, nil
		case answerLost && errors.Is(err, errNotFound):
			u.log.InfoContext(ctx, "the server completed an earlier attempt")
			return retry(ctx, u, func() (string, error) { return u.c.currentVersion(ctx) })
		case errors.Is(err, errBusy):
			if busySince.IsZero() {
				busySince = time.Now()
			}

			if time.Since(busySince) > maxBusyTime {
				return "", fmt.Errorf("complete upload: %w", err)
			}

			u.log.InfoContext(ctx, "the server is still completing the upload; waiting")

			if err := sleep(ctx, u.opts.BusyWait); err != nil {
				return "", err
			}
		case retryable(err):
			// A network error or a gateway's 5xx may hide a completion the
			// server went on to finish.
			answerLost = true

			if err := u.wait(ctx, err); err != nil {
				return "", err
			}
		case errors.Is(err, errGone):
			return "", u.gone(err)
		case isOffsetError(err):
			return "", err
		default:
			// The server deleted an upload it can't make a version of (a
			// checksum mismatch, an unreadable archive): start over.
			_ = removeState(u.opts.StatePath)
			return "", fmt.Errorf("complete upload: %w", err)
		}
	}
}

// gone forgets the upload, so the next run starts a new one.
func (u *uploader) gone(err error) error {
	if rerr := removeState(u.opts.StatePath); rerr != nil {
		return errors.Join(ErrUploadGone, err, rerr)
	}

	return fmt.Errorf("%w (%w)", ErrUploadGone, err)
}

// wait backs off after err, or gives up after too many failures in a row.
func (u *uploader) wait(ctx context.Context, err error) error {
	u.failures++
	if u.failures >= u.opts.Attempts {
		return fmt.Errorf("giving up after %d failed attempts: %w", u.failures, err)
	}

	d := min(u.opts.Backoff<<(u.failures-1), maxBackoff)
	u.log.WarnContext(ctx, "request failed; retrying", "error", err, "wait", d, "attempt", u.failures)

	return sleep(ctx, d)
}

// retry runs op until it succeeds or fails in a way retrying can't change.
// Its successes don't reset the count of failures in a row: asking for the
// offset between chunks that keep failing must not retry them forever.
func retry[T any](ctx context.Context, u *uploader, op func() (T, error)) (T, error) {
	for {
		v, err := op()
		if err == nil {
			return v, nil
		}

		if !retryable(err) {
			return v, err
		}

		if err := u.wait(ctx, err); err != nil {
			return v, err
		}
	}
}

func isOffsetError(err error) bool {
	_, ok := errors.AsType[*offsetError](err)
	return ok
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-t.C:
		return nil
	}
}

func cmpOr[T int | int64 | time.Duration](v, fallback T) T {
	if v == 0 {
		return fallback
	}

	return v
}
