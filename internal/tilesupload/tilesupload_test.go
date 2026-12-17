package tilesupload

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	testMap    = "6f1c1f9e-0000-4000-8000-000000000001"
	testToken  = "tmd_tiles_api_test"  //nolint:gosec // G101: a fake token for the fake server.
	wrongToken = "tmd_tiles_api_wrong" //nolint:gosec // G101: a fake token the fake server refuses.
	testChunk  = 1 << 10
	version1   = "1"
)

// fakeServer implements the tile server's side of the resumable upload,
// with hooks that make it fail like a real one can.
type fakeServer struct {
	t  *testing.T
	mu sync.Mutex

	uploads map[string]*fakeUpload
	nextID  int
	version string
	// published is the archive the last completion made a version of.
	published []byte
	// bytesIn counts the chunk bytes the server received, sent twice or not.
	bytesIn int

	// failPatch, when it returns a status, answers a PATCH with it, after
	// storing the chunk if stored is true.
	failPatch func(n int) (status int, stored bool)
	patches   int
	// failComplete answers the nth completion with a status, after
	// completing it if done is true.
	failComplete func(n int) (status int, done bool)
	completes    int
	// loseOnComplete drops that many bytes from the end of the upload's data
	// before the nth completion, as a crash before an fsync would.
	loseOnComplete func(n int) int
}

type fakeUpload struct {
	size   int64
	sha256 string
	data   []byte
}

func newFakeServer(t *testing.T) (*fakeServer, *httptest.Server) {
	t.Helper()

	f := &fakeServer{t: t, uploads: map[string]*fakeUpload{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /maps/{map}/uploads", f.create)
	mux.HandleFunc("HEAD /maps/{map}/uploads/{id}", f.head)
	mux.HandleFunc("PATCH /maps/{map}/uploads/{id}", f.patch)
	mux.HandleFunc("POST /maps/{map}/uploads/{id}/complete", f.complete)
	mux.HandleFunc("GET /maps/{map}", f.getMap)

	srv := httptest.NewServer(f.authorized(mux))
	t.Cleanup(srv.Close)

	return f, srv
}

func (f *fakeServer) authorized(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken || r.PathValue("map") != "" && r.PathValue("map") != testMap {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		next.ServeHTTP(w, r)
	})
}

func (f *fakeServer) addUpload(data []byte, received int) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.nextID++
	id := "u" + strconv.Itoa(f.nextID)
	sum := sha256.Sum256(data)
	f.uploads[id] = &fakeUpload{size: int64(len(data)), sha256: hex.EncodeToString(sum[:]), data: bytes.Clone(data[:received])}

	return id
}

func (f *fakeServer) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Size <= 0 || len(req.SHA256) != 64 {
		http.Error(w, "bad upload", http.StatusBadRequest)
		return
	}

	f.nextID++
	id := "u" + strconv.Itoa(f.nextID)
	f.uploads[id] = &fakeUpload{size: req.Size, sha256: req.SHA256}

	w.Header().Set("Location", r.URL.Path+"/"+id)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "mapId": testMap, "size": req.Size, "offset": 0})
}

func (f *fakeServer) head(w http.ResponseWriter, r *http.Request) {
	u, ok := f.uploads[r.PathValue("id")]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	w.Header().Set("Upload-Offset", strconv.Itoa(len(u.data)))
	w.WriteHeader(http.StatusOK)
}

func (f *fakeServer) patch(w http.ResponseWriter, r *http.Request) {
	u, ok := f.uploads[r.PathValue("id")]
	if !ok {
		http.Error(w, "upload expired", http.StatusGone)
		return
	}

	chunk, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read chunk: %v", err)
		return
	}

	f.bytesIn += len(chunk)
	f.patches++

	offset, err := strconv.Atoi(r.Header.Get("Upload-Offset"))
	if err != nil || offset != len(u.data) {
		w.Header().Set("Upload-Offset", strconv.Itoa(len(u.data)))
		http.Error(w, "offset mismatch", http.StatusConflict)

		return
	}

	status, stored := 0, true
	if f.failPatch != nil {
		status, stored = f.failPatch(f.patches)
	}

	if stored {
		u.data = append(u.data, chunk...)
	}

	if status != 0 {
		http.Error(w, "injected", status)
		return
	}

	w.Header().Set("Upload-Offset", strconv.Itoa(len(u.data)))
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeServer) complete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	u, ok := f.uploads[id]
	if !ok {
		http.Error(w, "upload not found", http.StatusNotFound)
		return
	}

	f.completes++

	if f.loseOnComplete != nil {
		u.data = u.data[:len(u.data)-f.loseOnComplete(f.completes)]
	}

	if int64(len(u.data)) < u.size {
		w.Header().Set("Upload-Offset", strconv.Itoa(len(u.data)))
		http.Error(w, "upload is not complete", http.StatusConflict)

		return
	}

	status, done := 0, true
	if f.failComplete != nil {
		status, done = f.failComplete(f.completes)
	}

	if done {
		sum := sha256.Sum256(u.data)
		if int64(len(u.data)) != u.size || hex.EncodeToString(sum[:]) != u.sha256 {
			delete(f.uploads, id)
			http.Error(w, "checksum mismatch", http.StatusUnprocessableEntity)

			return
		}

		delete(f.uploads, id)
		f.published = u.data
		f.version = version1
	}

	if status != 0 {
		http.Error(w, "injected", status)
		return
	}

	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": testMap, "currentVersion": f.version})
}

func (f *fakeServer) getMap(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(map[string]string{"id": testMap, "currentVersion": f.version})
}

// testArchive writes size random bytes to an archive in dir.
func testArchive(t *testing.T, dir string, size int) (string, []byte) {
	t.Helper()

	data := make([]byte, size)
	_, _ = rand.Read(data)

	path := filepath.Join(dir, "tiles.zip")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	return path, data
}

func testOptions(srvURL, dir, archive string) Options {
	return Options{
		Server:      srvURL,
		MapID:       testMap,
		Token:       testToken,
		ArchivePath: archive,
		StatePath:   filepath.Join(dir, "upload.json"),
		ChunkSize:   testChunk,
		Attempts:    4,
		Backoff:     time.Millisecond,
		BusyWait:    time.Millisecond,
	}
}

func assertNoState(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat(state file) error = %v, want not-exist", err)
	}
}

func TestUpload(t *testing.T) {
	t.Parallel()

	const size = 5*testChunk + 100

	tests := []struct {
		name string
		// setup prepares the server and the state file before Upload runs.
		setup       func(t *testing.T, f *fakeServer, data []byte, opts Options)
		wantBytesIn int
	}{
		{
			name:        "sends the archive in chunks",
			wantBytesIn: size,
		},
		{
			name: "resumes an upload from the state file",
			setup: func(t *testing.T, f *fakeServer, data []byte, opts Options) {
				t.Helper()
				writeState(t, f, data, opts, 3*testChunk)
			},
			wantBytesIn: size - 3*testChunk,
		},
		{
			name: "starts over when the server lost the upload",
			setup: func(t *testing.T, f *fakeServer, data []byte, opts Options) {
				t.Helper()
				writeState(t, f, data, opts, 3*testChunk)
				clear(f.uploads)
			},
			wantBytesIn: size,
		},
		{
			name: "asks for the offset after a lost answer",
			setup: func(t *testing.T, f *fakeServer, _ []byte, _ Options) {
				t.Helper()

				f.failPatch = func(n int) (int, bool) {
					if n == 2 {
						return http.StatusBadGateway, true
					}

					return 0, true
				}
			},
			wantBytesIn: size,
		},
		{
			name: "resends a chunk the server didn't store",
			setup: func(t *testing.T, f *fakeServer, _ []byte, _ Options) {
				t.Helper()

				f.failPatch = func(n int) (int, bool) {
					if n == 2 {
						return http.StatusServiceUnavailable, false
					}

					return 0, true
				}
			},
			wantBytesIn: size + testChunk,
		},
		{
			name: "falls back to the map's version when a completion's answer is lost",
			setup: func(t *testing.T, f *fakeServer, _ []byte, _ Options) {
				t.Helper()

				f.failComplete = func(n int) (int, bool) {
					if n == 1 {
						return http.StatusBadGateway, true
					}

					return 0, true
				}
			},
			wantBytesIn: size,
		},
		{
			name: "sends data again that the server lost",
			setup: func(t *testing.T, f *fakeServer, _ []byte, _ Options) {
				t.Helper()

				f.loseOnComplete = func(n int) int {
					if n == 1 {
						return 100
					}

					return 0
				}
			},
			wantBytesIn: size + 100,
		},
		{
			name: "waits while the server is still completing",
			setup: func(t *testing.T, f *fakeServer, _ []byte, _ Options) {
				t.Helper()

				f.failComplete = func(n int) (int, bool) {
					if n <= 2 {
						return http.StatusConflict, false
					}

					return 0, true
				}
			},
			wantBytesIn: size,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f, srv := newFakeServer(t)
			dir := t.TempDir()
			archive, data := testArchive(t, dir, size)
			opts := testOptions(srv.URL, dir, archive)

			if tt.setup != nil {
				tt.setup(t, f, data, opts)
			}

			got, err := Upload(t.Context(), opts)
			if err != nil {
				t.Fatalf("Upload() error = %v", err)
			}

			if got != version1 {
				t.Errorf("Upload() = %q, want %q", got, version1)
			}

			if !bytes.Equal(f.published, data) {
				t.Errorf("published %d bytes that differ from the %d byte archive", len(f.published), len(data))
			}

			if f.bytesIn != tt.wantBytesIn {
				t.Errorf("server received %d chunk bytes, want %d", f.bytesIn, tt.wantBytesIn)
			}

			assertNoState(t, opts.StatePath)
		})
	}
}

// writeState registers an upload holding the first received bytes of data
// with f and records it in the state file, as an interrupted run leaves it.
func writeState(t *testing.T, f *fakeServer, data []byte, opts Options, received int) {
	t.Helper()

	id := f.addUpload(data, received)
	sum := sha256.Sum256(data)

	err := saveState(opts.StatePath, state{
		Server: opts.Server, MapID: testMap, UploadID: id, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatalf("saveState() error = %v", err)
	}
}

func TestUploadFails(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		setup     func(f *fakeServer)
		token     string
		wantErr   error
		wantState bool
	}{
		{
			name: "forgets an upload the server expired",
			setup: func(f *fakeServer) {
				f.failPatch = func(int) (int, bool) {
					clear(f.uploads)
					return 0, false
				}
			},
			wantErr: ErrUploadGone,
		},
		{
			name: "forgets an upload the server refused to publish",
			setup: func(f *fakeServer) {
				f.failComplete = func(int) (int, bool) {
					for _, u := range f.uploads {
						u.data[0]++
					}

					return 0, true
				}
			},
		},
		{
			name: "keeps the state after persistent server errors",
			setup: func(f *fakeServer) {
				f.failPatch = func(n int) (int, bool) {
					if n >= 2 {
						return http.StatusInternalServerError, false
					}

					return 0, true
				}
			},
			wantState: true,
		},
		{
			name:  "gives up on a token the server refuses",
			token: wrongToken,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f, srv := newFakeServer(t)
			if tt.setup != nil {
				tt.setup(f)
			}

			dir := t.TempDir()
			archive, _ := testArchive(t, dir, 3*testChunk)

			opts := testOptions(srv.URL, dir, archive)
			if tt.token != "" {
				opts.Token = tt.token
			}

			_, err := Upload(t.Context(), opts)
			if err == nil {
				t.Fatal("Upload() error = nil, want an error")
			}

			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("Upload() error = %v, want %v", err, tt.wantErr)
			}

			_, statErr := os.Stat(opts.StatePath)
			if hasState := statErr == nil; hasState != tt.wantState {
				t.Errorf("state file left = %t, want %t", hasState, tt.wantState)
			}
		})
	}
}

func TestUploadStopsWhenCancelled(t *testing.T) {
	t.Parallel()

	f, srv := newFakeServer(t)
	dir := t.TempDir()
	archive, _ := testArchive(t, dir, 3*testChunk)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	f.failPatch = func(int) (int, bool) {
		cancel()
		return 0, true
	}

	_, err := Upload(ctx, testOptions(srv.URL, dir, archive))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Upload() error = %v, want context.Canceled", err)
	}

	if st := loadState(filepath.Join(dir, "upload.json")); st.UploadID == "" {
		t.Error("state file has no upload after cancelling, want one to resume")
	}
}

func TestUploadRejectsOptions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	archive, _ := testArchive(t, dir, 10)
	empty := filepath.Join(dir, "empty.zip")

	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	valid := testOptions("http://127.0.0.1:1", dir, archive)

	tests := []struct {
		name   string
		modify func(o *Options)
	}{
		{name: "relative server URL", modify: func(o *Options) { o.Server = "tiles.example.com" }},
		{name: "ftp server URL", modify: func(o *Options) { o.Server = "ftp://tiles.example.com" }},
		{name: "no map", modify: func(o *Options) { o.MapID = "" }},
		{name: "no token", modify: func(o *Options) { o.Token = "" }},
		{name: "chunk too large", modify: func(o *Options) { o.ChunkSize = MaxChunkSize + 1 }},
		{name: "missing archive", modify: func(o *Options) { o.ArchivePath = filepath.Join(dir, "missing.zip") }},
		{name: "empty archive", modify: func(o *Options) { o.ArchivePath = empty }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := valid
			tt.modify(&opts)

			if _, err := Upload(t.Context(), opts); err == nil {
				t.Error("Upload() error = nil, want an error")
			}
		})
	}
}

func TestStateResumes(t *testing.T) {
	t.Parallel()

	base := state{Server: "https://a", MapID: "m", UploadID: "u", Size: 10, SHA256: "h"}

	tests := []struct {
		name   string
		modify func(s *state)
		want   bool
	}{
		{name: "same archive and map", modify: func(*state) {}, want: true},
		{name: "no upload", modify: func(s *state) { s.UploadID = "" }},
		{name: "other server", modify: func(s *state) { s.Server = "https://b" }},
		{name: "other map", modify: func(s *state) { s.MapID = "n" }},
		{name: "other size", modify: func(s *state) { s.Size = 11 }},
		{name: "other checksum", modify: func(s *state) { s.SHA256 = "g" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := base
			tt.modify(&s)

			if got := s.resumes("https://a", "m", 10, "h"); got != tt.want {
				t.Errorf("resumes() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestLoadStateIgnoresBadFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")

	if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	for _, path := range []string{corrupt, filepath.Join(dir, "missing.json")} {
		if got := loadState(path); got != (state{}) {
			t.Errorf("loadState(%s) = %+v, want the zero state", path, got)
		}
	}
}

func TestRetryable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "network error", err: errors.New("connection reset"), want: true},
		{name: "server error", err: &statusError{status: http.StatusBadGateway}, want: true},
		{name: "busy", err: errBusy, want: true},
		{name: "bad request", err: &statusError{status: http.StatusBadRequest}},
		{name: "too many uploads", err: &statusError{status: http.StatusTooManyRequests}},
		{name: "gone", err: errGone},
		{name: "not found", err: errNotFound},
		{name: "offset mismatch", err: &offsetError{offset: 3}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := retryable(tt.err); got != tt.want {
				t.Errorf("retryable(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}
