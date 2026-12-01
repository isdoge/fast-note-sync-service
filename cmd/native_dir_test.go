package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cliRecordedReq struct {
	method string
	path   string
	query  string
	auth   string
	body   string
}

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func runNativeDirCMD(t *testing.T, handler http.Handler, token string, args ...string) (string, error) {
	t.Helper()
	cli := &nativeDirCLI{
		HTTPClient: &http.Client{Transport: handlerRoundTripper{handler: handler}},
	}
	cmd := newNativeDirCommandWithCLI(cli)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	fullArgs := append([]string{"--server", "http://fns.local", "--token", token}, args...)
	cmd.SetArgs(fullArgs)
	err := cmd.Execute()
	return buf.String(), err
}

func TestNativeDirCLI_StatusActionsAndJSON(t *testing.T) {
	var mu sync.Mutex
	var recorded []cliRecordedReq

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rawBody []byte
		if r.Body != nil {
			rawBody, _ = io.ReadAll(r.Body)
		}
		mu.Lock()
		recorded = append(recorded, cliRecordedReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			auth:   r.Header.Get("Authorization"),
			body:   string(rawBody),
		})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/cli/native-directories":
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"enabled":true,"allowedRoots":["/tmp"]}}`)
		case "/api/cli/native-directories/4/actions":
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"action":"scan","mapping":{"id":4,"initialized":false}}}`)
		case "/api/cli/native-directories/4/conflicts":
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":[{"id":9,"path":"a.md"}]}`)
		case "/api/cli/native-directories/4/conflicts/9/actions":
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"id":9,"state":"resolved"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":404,"status":false,"message":"not found"}`)
		}
	})

	// Human pretty print prints data block only.
	out, err := runNativeDirCMD(t, handler, "tok-1", "status")
	require.NoError(t, err)
	assert.Contains(t, out, `"allowedRoots"`)
	assert.NotContains(t, out, `"message": "ok"`)

	// --json prints full raw envelope.
	outJSON, err := runNativeDirCMD(t, handler, "tok-1", "--json", "status")
	require.NoError(t, err)
	var env nativeDirEnvelope
	require.NoError(t, json.Unmarshal([]byte(outJSON), &env))
	assert.Equal(t, 200, env.Code)
	assert.True(t, env.Status)

	for _, sub := range []string{"scan", "adopt", "enable", "disable", "rescan", "pause", "resume"} {
		_, err := runNativeDirCMD(t, handler, "tok-1", sub, "--id", "4")
		require.NoError(t, err, sub)
	}

	_, err = runNativeDirCMD(t, handler, "tok-1", "conflicts", "--id", "4")
	require.NoError(t, err)
	_, err = runNativeDirCMD(t, handler, "tok-1", "resolve", "--id", "4", "--conflict", "9", "--action", "keep_server")
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	for _, r := range recorded {
		assert.Equal(t, "Bearer tok-1", r.auth)
	}
	assert.Contains(t, recorded[2].body, `"scan"`)
	assert.Contains(t, recorded[3].body, `"adopt"`)
	assert.Contains(t, recorded[4].body, `"enable"`)
	assert.Contains(t, recorded[5].body, `"disable"`)
}

func TestNativeDirCLI_NoteAndFileGetPut(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/note":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"path":"a.md","content":"# 你好"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/note":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"path":"a.md","contentHash":"h1"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/file":
			if r.URL.Query().Get("path") == "missing.png" {
				// Simulate handler_file HTTP 200 JSON error without ETag.
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_, _ = io.WriteString(w, `{"code":455,"status":false,"message":"file not found"}`)
				return
			}
			w.Header().Set("ETag", `"etag-1"`)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0x00, 0xff, 'O', 'K'})
		case r.Method == http.MethodPost && r.URL.Path == "/api/file":
			require.NoError(t, r.ParseMultipartForm(1024*1024))
			assert.Equal(t, "Main", r.FormValue("vault"))
			assert.Equal(t, "pic.png", r.FormValue("path"))
			f, _, err := r.FormFile("file")
			require.NoError(t, err)
			f.Close()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"code":200,"status":true,"message":"ok","data":{"path":"pic.png","size":4}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// Note get stdout & --json
	out, err := runNativeDirCMD(t, handler, "tok", "note", "get", "--vault", "Main", "--path", "a.md")
	require.NoError(t, err)
	assert.Equal(t, "# 你好", out)

	outJSON, err := runNativeDirCMD(t, handler, "tok", "--json", "note", "get", "--vault", "Main", "--path", "a.md")
	require.NoError(t, err)
	assert.Contains(t, outJSON, `"# 你好"`)
	assert.Contains(t, outJSON, `"code":200`)

	// Note put
	dir := t.TempDir()
	noteSrc := filepath.Join(dir, "in.md")
	require.NoError(t, os.WriteFile(noteSrc, []byte("hello"), 0o644))
	outPut, err := runNativeDirCMD(t, handler, "tok", "note", "put", "--vault", "Main", "--path", "a.md", "--file", noteSrc)
	require.NoError(t, err)
	assert.Contains(t, outPut, `"contentHash": "h1"`)

	// File get missing (HTTP 200 JSON error) must fail and NOT create --out!
	missingOut := filepath.Join(dir, "should-not-exist.png")
	_, err = runNativeDirCMD(t, handler, "tok", "file", "get", "--vault", "Main", "--path", "missing.png", "--out", missingOut)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "file not found")
	_, statErr := os.Stat(missingOut)
	assert.True(t, os.IsNotExist(statErr), "failed file get must not create --out")

	// File get success writes binary bytes.
	binOut := filepath.Join(dir, "ok.bin")
	_, err = runNativeDirCMD(t, handler, "tok", "file", "get", "--vault", "Main", "--path", "ok.bin", "--out", binOut)
	require.NoError(t, err)
	gotBin, err := os.ReadFile(binOut)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x00, 0xff, 'O', 'K'}, gotBin)

	// File put multipart
	outFPut, err := runNativeDirCMD(t, handler, "tok", "--json", "file", "put", "--vault", "Main", "--path", "pic.png", "--file", binOut)
	require.NoError(t, err)
	assert.Contains(t, outFPut, `"size":4`)
}
