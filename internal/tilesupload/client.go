package tilesupload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Errors that tell the uploader what to do next.
var (
	// errGone means the server no longer has the upload: it expired, or its
	// data was lost. Only a new upload can go on.
	errGone = errors.New("upload is gone")
	// errNotFound means the server doesn't know the upload or the map.
	errNotFound = errors.New("not found")
	// errBusy means another request is using the upload, most often one of
	// ours the server is still finishing; waiting helps.
	errBusy = errors.New("upload is busy")
)

// offsetError is the server's answer to a request at the wrong offset: the
// data it holds ends at offset.
type offsetError struct{ offset int64 }

func (e *offsetError) Error() string {
	return "the server holds " + strconv.FormatInt(e.offset, 10) + " bytes"
}

// statusError is an answer retrying can't change (a 4xx), or might (5xx).
type statusError struct {
	status int
	msg    string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("server answered %d %s: %s", e.status, http.StatusText(e.status), e.msg)
}

// retryable reports whether trying err's request again may succeed: after a
// network error, a server error or a busy upload. A 429 is the limit of open
// uploads, which waiting doesn't lift.
func retryable(err error) bool {
	if se, ok := errors.AsType[*statusError](err); ok {
		return se.status >= http.StatusInternalServerError
	}

	return errors.Is(err, errBusy) || !isAnswer(err)
}

// isAnswer reports whether err is the server's answer rather than a failure
// to get one (a network error, a timeout).
func isAnswer(err error) bool {
	if _, ok := errors.AsType[*statusError](err); ok {
		return true
	}

	if _, ok := errors.AsType[*offsetError](err); ok {
		return true
	}

	return errors.Is(err, errGone) || errors.Is(err, errNotFound) || errors.Is(err, errBusy)
}

// client speaks the tile server's resumable upload protocol for one map.
type client struct {
	http   *http.Client
	server *url.URL
	token  string
	mapID  string
}

type session struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

type mapRecord struct {
	CurrentVersion string `json:"currentVersion"`
}

// mapURL escapes every element, so an id can't reach another path.
func (c *client) mapURL(parts ...string) string {
	escaped := make([]string, 0, len(parts)+2)
	escaped = append(escaped, "maps", url.PathEscape(c.mapID))

	for _, p := range parts {
		escaped = append(escaped, url.PathEscape(p))
	}

	return c.server.JoinPath(escaped...).String() //nolint:gosec // G125: every element is escaped above.
}

func (c *client) uploadsURL(parts ...string) string {
	return c.mapURL(append([]string{"uploads"}, parts...)...)
}

func (c *client) create(ctx context.Context, size int64, digest string) (session, error) {
	body, err := json.Marshal(map[string]any{"size": size, "sha256": digest})
	if err != nil {
		return session{}, fmt.Errorf("encode upload: %w", err)
	}

	resp, err := c.do(ctx, http.MethodPost, c.uploadsURL(), bytes.NewReader(body), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return session{}, err
	}

	defer closeBody(resp)

	if resp.StatusCode != http.StatusCreated {
		return session{}, answerError(resp)
	}

	var s session
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil || s.ID == "" {
		return session{}, fmt.Errorf("read the new upload: %w", errors.Join(err, errors.New("no upload id")))
	}

	return s, nil
}

// offset asks where the upload's data ends.
func (c *client) offset(ctx context.Context, uploadID string) (int64, error) {
	resp, err := c.do(ctx, http.MethodHead, c.uploadsURL(uploadID), nil, nil)
	if err != nil {
		return 0, err
	}

	defer closeBody(resp)

	if resp.StatusCode != http.StatusOK {
		return 0, answerError(resp)
	}

	return headerOffset(resp)
}

// sendChunk sends chunk at offset and returns the new offset.
func (c *client) sendChunk(ctx context.Context, uploadID string, offset int64, chunk []byte) (int64, error) {
	resp, err := c.do(ctx, http.MethodPatch, c.uploadsURL(uploadID), bytes.NewReader(chunk), map[string]string{
		"Upload-Offset": strconv.FormatInt(offset, 10),
		"Content-Type":  "application/offset+octet-stream",
	})
	if err != nil {
		return 0, err
	}

	defer closeBody(resp)

	if resp.StatusCode != http.StatusNoContent {
		return 0, answerError(resp)
	}

	return headerOffset(resp)
}

// complete asks the server to turn the upload into the map's next version,
// and returns that version.
func (c *client) complete(ctx context.Context, uploadID string) (string, error) {
	resp, err := c.do(ctx, http.MethodPost, c.uploadsURL(uploadID, "complete"), nil, nil)
	if err != nil {
		return "", err
	}

	defer closeBody(resp)

	if resp.StatusCode != http.StatusCreated {
		return "", answerError(resp)
	}

	return decodeVersion(resp)
}

// currentVersion returns the map's current version.
func (c *client) currentVersion(ctx context.Context) (string, error) {
	resp, err := c.do(ctx, http.MethodGet, c.mapURL(), nil, nil)
	if err != nil {
		return "", err
	}

	defer closeBody(resp)

	if resp.StatusCode != http.StatusOK {
		return "", answerError(resp)
	}

	return decodeVersion(resp)
}

func (c *client) do(ctx context.Context, method, target string, body io.Reader, header map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)

	for k, v := range header {
		req.Header.Set(k, v)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, req.URL.Path, err)
	}

	return resp, nil
}

func decodeVersion(resp *http.Response) (string, error) {
	var m mapRecord
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return "", fmt.Errorf("read the map: %w", err)
	}

	return m.CurrentVersion, nil
}

func headerOffset(resp *http.Response) (int64, error) {
	offset, err := strconv.ParseInt(resp.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || offset < 0 {
		return 0, fmt.Errorf("server sent no valid Upload-Offset (%q)", resp.Header.Get("Upload-Offset"))
	}

	return offset, nil
}

// answerError turns a response other than the expected one into an error.
func answerError(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	text := strings.TrimSpace(string(msg))

	switch resp.StatusCode {
	case http.StatusGone:
		return fmt.Errorf("%w: %s", errGone, text)
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", errNotFound, text)
	case http.StatusConflict:
		// With Upload-Offset the conflict is about where the data ends;
		// without, another request holds the upload (or the map is
		// mirrored, which waiting can't fix; the retries run out then).
		if offset, err := headerOffset(resp); err == nil {
			return &offsetError{offset: offset}
		}

		return fmt.Errorf("%w: %s", errBusy, text)
	default:
		return &statusError{status: resp.StatusCode, msg: text}
	}
}

func closeBody(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	_ = resp.Body.Close()
}
