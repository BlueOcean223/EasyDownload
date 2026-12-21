package fetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDownload200ProducesVerifiedTemporaryFile(t *testing.T) {
	payload := []byte("hello")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "test-agent" {
			http.Error(w, "missing user agent", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Accept-Encoding") != "identity" {
			http.Error(w, "byte transfers must use identity encoding", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	dir := t.TempDir()
	tempPath := filepath.Join(dir, "out.part")
	finalPath := filepath.Join(dir, "out.txt")
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, Headers: map[string]string{"User-Agent": "test-agent", "Accept-Encoding": "gzip"},
	}, Destination{TemporaryPath: tempPath}, nil)
	require.NoError(t, err)
	require.Equal(t, int64(len(payload)), result.Downloaded)
	require.Equal(t, tempPath, result.TemporaryPath)
	require.Equal(t, sha256Hex(payload), result.SHA256)
	require.Equal(t, `"v1"`, result.Validator.ETag)
	require.FileExists(t, tempPath)
	require.NoFileExists(t, finalPath)
	require.FileExists(t, result.ResumeStatePath)
	require.Equal(t, payload, mustReadFile(t, tempPath))
}

func TestDownloadResumesWithETagAndIfRange(t *testing.T) {
	payload := []byte("hello world")
	var gotRange atomic.Value
	var gotIfRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		gotIfRange.Store(r.Header.Get("If-Range"))
		if r.Header.Get("Range") != "bytes=6-" || r.Header.Get("If-Range") != `"v1"` {
			http.Error(w, "bad range request", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 6-10/11")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[6:])
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:6], 0o644))
	writeState(t, destination, resumeState{
		SelectedURL: server.URL, ETag: `"v1"`, Total: int64(len(payload)), TotalKnown: true,
	})

	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, Identity: ResourceIdentity{ExpectedSize: int64(len(payload))},
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, "bytes=6-", gotRange.Load())
	require.Equal(t, `"v1"`, gotIfRange.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.Equal(t, sha256Hex(payload), result.SHA256)
}

func TestDownloadResumesWithLastModifiedIfRange(t *testing.T) {
	payload := []byte("abcdefghij")
	lastModified := "Wed, 21 Oct 2015 07:28:00 GMT"
	var gotIfRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIfRange.Store(r.Header.Get("If-Range"))
		w.Header().Set("Last-Modified", lastModified)
		w.Header().Set("Content-Range", "bytes 4-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[4:])
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:4], 0o644))
	writeState(t, destination, resumeState{
		SelectedURL: server.URL, LastModified: lastModified, Total: 10, TotalKnown: true,
	})
	_, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.Equal(t, lastModified, gotIfRange.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestDownloadRejectsInvalid206WithoutAppending(t *testing.T) {
	tests := []struct {
		name         string
		contentRange string
		etag         string
	}{
		{name: "missing content range", etag: `"v1"`},
		{name: "malformed content range", contentRange: "bytes nope", etag: `"v1"`},
		{name: "wrong start", contentRange: "bytes 4-10/11", etag: `"v1"`},
		{name: "wrong total", contentRange: "bytes 5-11/12", etag: `"v1"`},
		{name: "missing validator", contentRange: "bytes 5-10/11"},
		{name: "changed validator", contentRange: "bytes 5-10/11", etag: `"v2"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefix := []byte("hello")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.contentRange != "" {
					w.Header().Set("Content-Range", tt.contentRange)
				}
				if tt.etag != "" {
					w.Header().Set("ETag", tt.etag)
				}
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte(" world"))
			}))
			defer server.Close()

			destination := testDestination(t)
			require.NoError(t, os.WriteFile(destination.TemporaryPath, prefix, 0o644))
			writeState(t, destination, resumeState{
				SelectedURL: server.URL, ETag: `"v1"`, Total: 11, TotalKnown: true,
			})
			_, err := New(server.Client()).Download(context.Background(), Request{
				URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
			}, destination, nil)
			require.Error(t, err)
			var fetchErr *Error
			require.True(t, errors.As(err, &fetchErr))
			require.Contains(t, []ErrorKind{ErrorIntegrity, ErrorIdentityMismatch}, fetchErr.Kind)
			require.Equal(t, prefix, mustReadFile(t, destination.TemporaryPath))
		})
	}
}

func TestRangeIgnored200SafelyRestartsAndEmitsReset(t *testing.T) {
	payload := []byte("new-content")
	var gotRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		w.Header().Set("ETag", `"v2"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, []byte("old"), 0o644))
	writeState(t, destination, resumeState{
		SelectedURL: server.URL, ETag: `"v1"`, Total: 11, TotalKnown: true,
	})
	var events []Progress
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
	}, destination, func(progress Progress) {
		events = append(events, progress)
	})
	require.NoError(t, err)
	require.False(t, result.Resumed)
	require.Equal(t, "bytes=3-", gotRange.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.True(t, containsProgressKind(events, ProgressReset))
	state := readState(t, destination)
	require.Equal(t, `"v2"`, state.ETag)
	require.Equal(t, int64(len(payload)), state.Total)
}

func TestRequireRangePreservesPartialWhenServerReturns200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v2"`)
		_, _ = w.Write([]byte("replacement"))
	}))
	defer server.Close()

	destination := testDestination(t)
	prefix := []byte("old")
	require.NoError(t, os.WriteFile(destination.TemporaryPath, prefix, 0o644))
	writeState(t, destination, resumeState{SelectedURL: server.URL, ETag: `"v1"`, Total: 10, TotalKnown: true})
	_, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	requireFetchErrorKind(t, err, ErrorRangeUnsupported)
	require.Equal(t, prefix, mustReadFile(t, destination.TemporaryPath))
	require.FileExists(t, destination.ResumeStatePath)
}

func Test416CompletesAlreadyDownloadedPartial(t *testing.T) {
	payload := []byte("complete")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes */8")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload, 0o644))
	writeState(t, destination, resumeState{SelectedURL: server.URL, ETag: `"v1"`, Total: 8, TotalKnown: true})
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, Identity: ResourceIdentity{ExpectedSize: 8},
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, sha256Hex(payload), result.SHA256)
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestInvalid416SafelyRestarts(t *testing.T) {
	payload := []byte("new-data")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Range") != "" {
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Range", "bytes */8")
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("ETag", `"v2"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, []byte("old"), 0o644))
	writeState(t, destination, resumeState{SelectedURL: server.URL, ETag: `"v1"`, Total: 3, TotalKnown: true})
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
	}, destination, nil)
	require.NoError(t, err)
	require.Equal(t, int32(2), requests.Load())
	require.False(t, result.Resumed)
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestEquivalentMirrorResumesOnlyWhenIdentityMatches(t *testing.T) {
	payload := []byte("abcdefghij")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	var mirrorRange atomic.Value
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorRange.Store(r.Header.Get("Range"))
		w.Header().Set("ETag", `"same"`)
		w.Header().Set("Content-Range", "bytes 5-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[5:])
	}))
	defer mirror.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:5], 0o644))
	writeState(t, destination, resumeState{SelectedURL: primary.URL, ETag: `"same"`, Total: 10, TotalKnown: true})
	result, err := New(mirror.Client()).Download(context.Background(), Request{
		URL: primary.URL, EquivalentMirrorURLs: []string{mirror.URL},
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.Equal(t, mirror.URL, result.URL)
	require.Equal(t, "bytes=5-", mirrorRange.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestEquivalentMirrorChangedValidatorNeverSplicesPartial(t *testing.T) {
	oldPayload := []byte("AAAAABBBBB")
	newPayload := []byte("01234VWXYZ")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "primary unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	var mirrorRequests atomic.Int32
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorRequests.Add(1)
		w.Header().Set("ETag", `"new"`)
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 5-9/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(newPayload[5:])
			return
		}
		_, _ = w.Write(newPayload)
	}))
	defer mirror.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, oldPayload[:5], 0o644))
	writeState(t, destination, resumeState{SelectedURL: primary.URL, ETag: `"old"`, Total: 10, TotalKnown: true})
	var events []Progress
	result, err := New(mirror.Client()).Download(context.Background(), Request{
		URL: primary.URL, EquivalentMirrorURLs: []string{mirror.URL},
		ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
	}, destination, func(progress Progress) {
		events = append(events, progress)
	})
	require.NoError(t, err)
	require.Equal(t, int32(2), mirrorRequests.Load())
	require.False(t, result.Resumed)
	require.Equal(t, newPayload, mustReadFile(t, destination.TemporaryPath))
	require.NotEqual(t, append(oldPayload[:5], newPayload[5:]...), mustReadFile(t, destination.TemporaryPath))
	require.True(t, containsProgressKind(events, ProgressReset))
}

func TestMissingOrCorruptSidecarForcesSafeRedownload(t *testing.T) {
	for _, test := range []struct {
		name    string
		sidecar []byte
	}{
		{name: "missing"},
		{name: "corrupt", sidecar: []byte("{")},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := []byte("fresh")
			var gotRange atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotRange.Store(r.Header.Get("Range"))
				w.Header().Set("ETag", `"fresh"`)
				_, _ = w.Write(payload)
			}))
			defer server.Close()
			destination := testDestination(t)
			require.NoError(t, os.WriteFile(destination.TemporaryPath, []byte("stale"), 0o644))
			if test.sidecar != nil {
				require.NoError(t, os.WriteFile(destination.ResumeStatePath, test.sidecar, 0o600))
			}
			_, err := New(server.Client()).Download(context.Background(), Request{
				URL: server.URL, ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
			}, destination, nil)
			require.NoError(t, err)
			require.Equal(t, "", gotRange.Load())
			require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
		})
	}
}

func TestNetworkShortReadRetriesWithValidatedRange(t *testing.T) {
	payload := []byte("0123456789")
	var requests atomic.Int32
	var secondRange atomic.Value
	var secondIfRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := requests.Add(1)
		w.Header().Set("ETag", `"v1"`)
		if current == 1 {
			w.Header().Set("Content-Length", "10")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:5])
			return
		}
		secondRange.Store(r.Header.Get("Range"))
		secondIfRange.Store(r.Header.Get("If-Range"))
		w.Header().Set("Content-Range", "bytes 5-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[5:])
	}))
	defer server.Close()

	destination := testDestination(t)
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:          server.URL,
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
		RetryPolicy:  RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond},
	}, destination, nil)
	require.NoError(t, err)
	require.Equal(t, int32(2), requests.Load())
	require.Equal(t, "bytes=5-", secondRange.Load())
	require.Equal(t, `"v1"`, secondIfRange.Load())
	require.True(t, result.Resumed)
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestTooManyRequestsIsNotRetriedUnlessExplicitlyConfigured(t *testing.T) {
	t.Run("default policy does not retry platform risk control", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer server.Close()

		_, err := New(server.Client()).Download(context.Background(), Request{
			URL:                  server.URL,
			EquivalentMirrorURLs: []string{server.URL + "?mirror=1"},
			RetryPolicy:          RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Millisecond},
		}, testDestination(t), nil)
		requireFetchErrorKind(t, err, ErrorStatusCode)
		require.Equal(t, int32(1), requests.Load())
		var fetchErr *Error
		require.ErrorAs(t, err, &fetchErr)
		require.Equal(t, 1, fetchErr.Attempts)
	})

	t.Run("caller may explicitly opt in", func(t *testing.T) {
		payload := []byte("ok")
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if requests.Add(1) < 3 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write(payload)
		}))
		defer server.Close()

		result, err := New(server.Client()).Download(context.Background(), Request{
			URL: server.URL,
			RetryPolicy: RetryPolicy{
				MaxAttempts:          3,
				InitialBackoff:       time.Millisecond,
				RetryableStatusCodes: []int{http.StatusTooManyRequests},
			},
		}, testDestination(t), nil)
		require.NoError(t, err)
		require.Equal(t, int32(3), requests.Load())
		require.Equal(t, 3, result.Attempts)
	})
}

func TestNoProgressTimeoutCancelsStalledBodyWithStructuredError(t *testing.T) {
	handlerDone := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "5")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		handlerDone <- struct{}{}
	}))
	defer server.Close()

	_, err := New(server.Client()).Download(context.Background(), Request{
		URL:               server.URL,
		NoProgressTimeout: 30 * time.Millisecond,
		RetryPolicy:       RetryPolicy{MaxAttempts: 1},
	}, testDestination(t), nil)
	requireFetchErrorKind(t, err, ErrorTimeout)
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("stalled HTTP handler was not canceled")
	}
}

func TestTimeoutRetriesAfterSafeReset(t *testing.T) {
	payload := []byte("hello world")
	var requests atomic.Int32
	progressObserved := make(chan struct{}, 1)
	doer := httpDoerFunc(func(request *http.Request) (*http.Response, error) {
		current := requests.Add(1)
		var body io.ReadCloser
		if current == 1 {
			body = &timeoutAfterProgressBody{
				reader:           bytes.NewReader(payload[:5]),
				progressObserved: progressObserved,
			}
		} else {
			body = io.NopCloser(bytes.NewReader(payload))
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        make(http.Header),
			Body:          body,
			ContentLength: int64(len(payload)),
			Request:       request,
		}, nil
	})

	var progressEvents []Progress
	destination := testDestination(t)
	result, err := New(doer).Download(context.Background(), Request{
		URL: "https://example.test/video",
		ResumePolicy: ResumePolicy{
			Enabled:                 true,
			RestartWhenRangeIgnored: true,
		},
		RetryPolicy: RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Nanosecond},
	}, destination, func(progress Progress) {
		progressEvents = append(progressEvents, progress)
		if progress.Kind == ProgressUpdate && progress.Downloaded == 5 {
			select {
			case progressObserved <- struct{}{}:
			default:
			}
		}
	})
	require.NoError(t, err)
	require.Equal(t, int32(2), requests.Load())
	require.Equal(t, 2, result.Attempts)
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.True(t, progressResetFollowsDownloadedBytes(progressEvents), "events=%+v", progressEvents)
}

type httpDoerFunc func(*http.Request) (*http.Response, error)

func (doer httpDoerFunc) Do(request *http.Request) (*http.Response, error) {
	return doer(request)
}

type timeoutAfterProgressBody struct {
	reader           *bytes.Reader
	progressObserved <-chan struct{}
}

func (body *timeoutAfterProgressBody) Read(buffer []byte) (int, error) {
	if body.reader.Len() > 0 {
		return body.reader.Read(buffer)
	}
	<-body.progressObserved
	return 0, context.DeadlineExceeded
}

func (*timeoutAfterProgressBody) Close() error {
	return nil
}

func TestNoProgressTimeoutResetsWhenBytesArrive(t *testing.T) {
	payload := []byte("12345")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		for _, value := range payload {
			_, _ = w.Write([]byte{value})
			flusher.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer server.Close()

	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:               server.URL,
		NoProgressTimeout: 150 * time.Millisecond,
	}, testDestination(t), nil)
	require.NoError(t, err)
	require.Equal(t, int64(len(payload)), result.Downloaded)
}

func TestExpectedSHA256MismatchRemovesUntrustedPartial(t *testing.T) {
	payload := []byte("wrong")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	destination := testDestination(t)
	_, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL, Identity: ResourceIdentity{SHA256: sha256Hex([]byte("right"))},
	}, destination, nil)
	requireFetchErrorKind(t, err, ErrorIntegrity)
	require.NoFileExists(t, destination.TemporaryPath)
	require.NoFileExists(t, destination.ResumeStatePath)
}

func TestSidecarAtomicReplacementLeavesLatestValidState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "download.resume.json")
	store := fileSidecarStore{}
	require.NoError(t, store.Save(path, resumeState{SelectedURL: "https://one.example", ETag: `"one"`}))
	require.NoError(t, store.Save(path, resumeState{SelectedURL: "https://two.example", ETag: `"two"`, Total: 42, TotalKnown: true}))
	state, err := store.Load(path)
	require.NoError(t, err)
	require.Equal(t, "https://two.example", state.SelectedURL)
	require.Equal(t, `"two"`, state.ETag)
	require.Equal(t, int64(42), state.Total)
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*"))
	require.NoError(t, err)
	require.Empty(t, leftovers)
}

func TestSidecarSaveFaultsPreserveOldIdentityAndPreventAppend(t *testing.T) {
	for _, stage := range []sidecarSaveStage{
		sidecarStageCreate,
		sidecarStageWrite,
		sidecarStageSync,
		sidecarStageReplace,
	} {
		t.Run(string(stage), func(t *testing.T) {
			payload := []byte("hello world")
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			}))
			defer primary.Close()
			mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "bytes=5-", r.Header.Get("Range"))
				require.Equal(t, `"v1"`, r.Header.Get("If-Range"))
				w.Header().Set("ETag", `"v1"`)
				w.Header().Set("Content-Range", "bytes 5-10/11")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[5:])
			}))
			defer mirror.Close()

			destination := testDestination(t)
			require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:5], 0o644))
			initialState := resumeState{
				SelectedURL: primary.URL,
				ETag:        `"v1"`,
				Total:       int64(len(payload)),
				TotalKnown:  true,
			}
			writeState(t, destination, initialState)
			oldSidecar := mustReadFile(t, destination.ResumeStatePath)

			client := &Client{
				doer: primary.Client(),
				sidecars: fileSidecarStore{beforeSaveStage: func(current sidecarSaveStage) error {
					if current == stage {
						return errors.New("injected sidecar failure")
					}
					return nil
				}},
			}
			_, err := client.Download(context.Background(), Request{
				URL:                  primary.URL,
				EquivalentMirrorURLs: []string{mirror.URL},
				ResumePolicy:         ResumePolicy{Enabled: true, RequireRange: true},
			}, destination, nil)
			requireFetchErrorKind(t, err, ErrorResumeState)
			require.Equal(t, payload[:5], mustReadFile(t, destination.TemporaryPath), "failed identity update must not append bytes")
			require.Equal(t, oldSidecar, mustReadFile(t, destination.ResumeStatePath), "atomic save must preserve the previous complete sidecar")
			leftovers, globErr := filepath.Glob(filepath.Join(filepath.Dir(destination.ResumeStatePath), "."+filepath.Base(destination.ResumeStatePath)+".tmp-*"))
			require.NoError(t, globErr)
			require.Empty(t, leftovers)
		})
	}
}

func TestSidecarDirectorySyncFaultOccursAfterCommittedReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "download.resume.json")
	require.NoError(t, (fileSidecarStore{}).Save(path, resumeState{SelectedURL: "https://old.example", ETag: `"old"`}))
	store := fileSidecarStore{beforeSaveStage: func(stage sidecarSaveStage) error {
		if stage == sidecarStageDirSync {
			return errors.New("injected directory sync failure")
		}
		return nil
	}}

	// Replace already committed, so Save must not claim the old state remains
	// active merely because the post-commit durability sync could not run.
	require.NoError(t, store.Save(path, resumeState{SelectedURL: "https://new.example", ETag: `"new"`}))
	state, err := (fileSidecarStore{}).Load(path)
	require.NoError(t, err)
	require.Equal(t, "https://new.example", state.SelectedURL)
	require.Equal(t, `"new"`, state.ETag)
}

func TestMultipartDownloadsValidatedPartsAndAssemblesInOrder(t *testing.T) {
	payload := []byte("0123456789abcdef")
	var rangedRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var start, end int64
		_, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
		require.NoError(t, err)
		require.GreaterOrEqual(t, start, int64(0))
		require.Less(t, end, int64(len(payload)))
		if start > 0 || end > 0 {
			require.Equal(t, `"entity-v1"`, r.Header.Get("If-Range"))
			rangedRequests.Add(1)
		}
		w.Header().Set("ETag", `"entity-v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	destination := testDestination(t)
	var progressEvents []Progress
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:             server.URL,
		Identity:        ResourceIdentity{ExpectedSize: int64(len(payload)), SHA256: sha256Hex(payload)},
		MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: 4, Threshold: 1},
	}, destination, func(progress Progress) {
		progressEvents = append(progressEvents, progress)
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, rangedRequests.Load(), int32(4))
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.Equal(t, sha256Hex(payload), result.SHA256)
	require.Equal(t, int64(len(payload)), result.Total)
	require.Equal(t, int64(len(payload)), progressEvents[len(progressEvents)-1].Downloaded)
	for index := 1; index < len(progressEvents); index++ {
		if progressEvents[index].Kind == ProgressUpdate && progressEvents[index-1].Kind == ProgressUpdate {
			require.GreaterOrEqual(t, progressEvents[index].Downloaded, progressEvents[index-1].Downloaded)
		}
	}
	require.NoDirExists(t, destination.TemporaryPath+".multipart")
}

func TestMultipartRejectsPartIdentityOrTotalChangeBeforeAssembly(t *testing.T) {
	for _, test := range []struct {
		name string
		kind ErrorKind
		edit func(http.Header, int64, int64, int64)
	}{
		{
			name: "validator changes",
			kind: ErrorIdentityMismatch,
			edit: func(header http.Header, start, _, _ int64) {
				if start >= 4 {
					header.Set("ETag", `"entity-v2"`)
				}
			},
		},
		{
			name: "total changes",
			kind: ErrorIntegrity,
			edit: func(header http.Header, start, end, total int64) {
				if start >= 4 {
					header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total+1))
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := []byte("0123456789abcdef")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var start, end int64
				_, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
				require.NoError(t, err)
				w.Header().Set("ETag", `"entity-v1"`)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				test.edit(w.Header(), start, end, int64(len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			}))
			defer server.Close()

			destination := testDestination(t)
			_, err := New(server.Client()).Download(context.Background(), Request{
				URL:             server.URL,
				MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: 4, Threshold: 1},
			}, destination, nil)
			requireFetchErrorKind(t, err, test.kind)
			require.NoFileExists(t, destination.TemporaryPath)
			require.NoDirExists(t, destination.TemporaryPath+".multipart")
		})
	}
}

func TestProbeReturnsValidator(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			http.Error(w, "expected HEAD", http.StatusBadRequest)
			return
		}
		require.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Length", "12")
		w.Header().Set("ETag", `"probe"`)
	}))
	defer server.Close()
	probe, err := New(server.Client()).Probe(context.Background(), ProbeRequest{
		URL:     server.URL,
		Headers: map[string]string{"Accept-Encoding": "gzip"},
	})
	require.NoError(t, err)
	require.True(t, probe.AcceptRanges)
	require.Equal(t, int64(12), probe.ContentSize)
	require.Equal(t, "video/mp4", probe.ContentType)
	require.Equal(t, `"probe"`, probe.Validator.ETag)
}

func testDestination(t *testing.T) Destination {
	t.Helper()
	dir := t.TempDir()
	return Destination{
		TemporaryPath:   filepath.Join(dir, "download.part"),
		ResumeStatePath: filepath.Join(dir, "download.resume.json"),
	}
}

func writeState(t *testing.T, destination Destination, state resumeState) {
	t.Helper()
	state.Version = resumeStateVersion
	require.NoError(t, (fileSidecarStore{}).Save(destination.ResumeStatePath, state))
}

func readState(t *testing.T, destination Destination) resumeState {
	t.Helper()
	state, err := (fileSidecarStore{}).Load(destination.ResumeStatePath)
	require.NoError(t, err)
	return state
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func requireFetchErrorKind(t *testing.T, err error, kind ErrorKind) {
	t.Helper()
	require.Error(t, err)
	var fetchErr *Error
	require.True(t, errors.As(err, &fetchErr), fmt.Sprintf("error type: %T", err))
	require.Equal(t, kind, fetchErr.Kind)
}

func containsProgressKind(events []Progress, kind ProgressKind) bool {
	for _, event := range events {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

func progressResetFollowsDownloadedBytes(events []Progress) bool {
	sawDownloadedBytes := false
	for _, event := range events {
		if event.Kind == ProgressUpdate && event.Downloaded > 0 {
			sawDownloadedBytes = true
		}
		if sawDownloadedBytes && event.Kind == ProgressReset {
			return true
		}
	}
	return false
}

func TestValidateSHA256RejectsMalformedValue(t *testing.T) {
	destination := testDestination(t)
	_, err := New(nil).Download(context.Background(), Request{
		URL: "https://example.invalid", Identity: ResourceIdentity{SHA256: strings.Repeat("x", 64)},
	}, destination, nil)
	require.ErrorContains(t, err, "SHA256")
}

func TestDownloadResumesAcrossRefreshedSignedURLsWithResourceKey(t *testing.T) {
	payload := []byte("0123456789abcdef")
	var gotRange atomic.Value
	var gotIfRange atomic.Value
	var gotQuery atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		gotIfRange.Store(r.Header.Get("If-Range"))
		gotQuery.Store(r.URL.RawQuery)
		require.Equal(t, "bytes=6-", r.Header.Get("Range"))
		require.Equal(t, `"v1"`, r.Header.Get("If-Range"))
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 6-15/16")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[6:])
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:6], 0o644))
	writeState(t, destination, resumeState{
		ResourceKey: "media:video:1080p",
		SelectedURL: server.URL + "/stream.m4s?deadline=100&sign=old",
		ETag:        `"v1"`,
		Total:       int64(len(payload)),
		TotalKnown:  true,
	})

	refreshedURL := server.URL + "/stream.m4s?deadline=200&sign=new"
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: refreshedURL,
		Identity: ResourceIdentity{
			Key:          "media:video:1080p",
			ExpectedSize: int64(len(payload)),
		},
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, refreshedURL, result.URL)
	require.Equal(t, "bytes=6-", gotRange.Load())
	require.Equal(t, `"v1"`, gotIfRange.Load())
	require.Equal(t, "deadline=200&sign=new", gotQuery.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.Equal(t, sha256Hex(payload), result.SHA256)
	state := readState(t, destination)
	require.Equal(t, refreshedURL, state.SelectedURL)
	require.Equal(t, "media:video:1080p", state.ResourceKey)
}

func TestDownloadRejectsMismatchedResourceKeyAndRestartsSafely(t *testing.T) {
	payload := []byte("fresh-4k-stream!")
	var gotRange atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, []byte("stale-"), 0o644))
	writeState(t, destination, resumeState{
		ResourceKey: "media:video:1080p",
		SelectedURL: server.URL + "/stream.m4s?sign=old",
		ETag:        `"v1"`,
		Total:       int64(len(payload)),
		TotalKnown:  true,
	})

	var events []Progress
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL + "/stream.m4s?sign=new",
		Identity: ResourceIdentity{
			Key:          "media:video:4k",
			ExpectedSize: int64(len(payload)),
		},
		ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
	}, destination, func(progress Progress) {
		events = append(events, progress)
	})
	require.NoError(t, err)
	require.False(t, result.Resumed)
	require.Equal(t, "", gotRange.Load())
	require.True(t, containsProgressKind(events, ProgressReset))
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestDownloadPrefersMatchingMirrorOriginOnResume(t *testing.T) {
	payload := []byte("abcdefghij")
	var otherMirrorHits atomic.Int32
	otherMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherMirrorHits.Add(1)
		http.Error(w, "should not be tried before original mirror", http.StatusInternalServerError)
	}))
	defer otherMirror.Close()

	var preferredHits atomic.Int32
	preferredMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		preferredHits.Add(1)
		require.Equal(t, "bytes=4-", r.Header.Get("Range"))
		require.Equal(t, `"v1"`, r.Header.Get("If-Range"))
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 4-9/10")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[4:])
	}))
	defer preferredMirror.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload[:4], 0o644))
	writeState(t, destination, resumeState{
		ResourceKey: "media:video:1080p",
		SelectedURL: preferredMirror.URL + "/video.m4s?sign=old",
		ETag:        `"v1"`,
		Total:       int64(len(payload)),
		TotalKnown:  true,
	})

	result, err := New(preferredMirror.Client()).Download(context.Background(), Request{
		URL:                  otherMirror.URL + "/video.m4s?sign=new",
		EquivalentMirrorURLs: []string{preferredMirror.URL + "/video.m4s?sign=new"},
		Identity:             ResourceIdentity{Key: "media:video:1080p", ExpectedSize: int64(len(payload))},
		ResumePolicy:         ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, int32(0), otherMirrorHits.Load())
	require.Equal(t, int32(1), preferredHits.Load())
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func Test416WithoutValidatorVerifiesViaTailProbeAndCompletes(t *testing.T) {
	payload := []byte("0123456789abcdef")
	var requests []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		mu.Lock()
		requests = append(requests, rangeHeader)
		mu.Unlock()
		switch rangeHeader {
		case "bytes=16-":
			// Simulate CDNs that strip ETag/Last-Modified on 416 responses.
			w.Header().Set("Content-Range", "bytes */16")
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		case "bytes=15-15":
			require.Equal(t, `"v1"`, r.Header.Get("If-Range"))
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Range", "bytes 15-15/16")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[15:16])
		default:
			http.Error(w, "unexpected full redownload: "+rangeHeader, http.StatusBadRequest)
		}
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload, 0o644))
	writeState(t, destination, resumeState{
		SelectedURL: server.URL,
		ETag:        `"v1"`,
		Total:       int64(len(payload)),
		TotalKnown:  true,
	})

	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:          server.URL,
		Identity:     ResourceIdentity{ExpectedSize: int64(len(payload))},
		ResumePolicy: ResumePolicy{Enabled: true, RequireRange: true},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, sha256Hex(payload), result.SHA256)
	require.Equal(t, []string{"bytes=16-", "bytes=15-15"}, requests)
}

func Test416TailProbeDetectsCorruptedTailByteAndSafelyRestarts(t *testing.T) {
	payload := []byte("0123456789abcdef")
	corrupted := append([]byte(nil), payload...)
	corrupted[len(corrupted)-1] ^= 0xff
	var fullDownloadHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Range") {
		case "bytes=16-":
			w.Header().Set("Content-Range", "bytes */16")
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		case "bytes=15-15":
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Content-Range", "bytes 15-15/16")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[15:16])
		case "":
			fullDownloadHits.Add(1)
			w.Header().Set("ETag", `"v1"`)
			_, _ = w.Write(payload)
		default:
			http.Error(w, "unexpected range", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, corrupted, 0o644))
	writeState(t, destination, resumeState{
		SelectedURL: server.URL,
		ETag:        `"v1"`,
		Total:       int64(len(payload)),
		TotalKnown:  true,
	})

	var events []Progress
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:          server.URL,
		Identity:     ResourceIdentity{ExpectedSize: int64(len(payload))},
		ResumePolicy: ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
	}, destination, func(progress Progress) {
		events = append(events, progress)
	})
	require.NoError(t, err)
	require.False(t, result.Resumed)
	require.Equal(t, int32(1), fullDownloadHits.Load())
	require.True(t, containsProgressKind(events, ProgressReset))
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
}

func TestMultipartPauseAndResumeAcrossRefreshedSignedURLsReusesCompletedAndPartialChunks(t *testing.T) {
	payload := []byte("0123456789abcdefghijklmnopqrstuv") // 32 bytes = 4 x 8-byte chunks
	var phase atomic.Int32
	phase.Store(1)

	part0Done := make(chan struct{})
	part1HalfSent := make(chan struct{})
	var part0Once sync.Once
	var part1Once sync.Once

	var run2Mu sync.Mutex
	var run2Ranges []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var start, end int64
		_, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
		require.NoError(t, err)
		w.Header().Set("ETag", `"multi-v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", end-start+1))
		w.WriteHeader(http.StatusPartialContent)

		if start == 0 && end == 0 {
			_, _ = w.Write(payload[:1])
			return
		}

		if phase.Load() == 1 {
			switch start {
			case 0:
				_, _ = w.Write(payload[start : end+1])
				w.(http.Flusher).Flush()
				part0Once.Do(func() { close(part0Done) })
			case 8:
				_, _ = w.Write(payload[8:12]) // 4 of 8 bytes
				w.(http.Flusher).Flush()
				part1Once.Do(func() { close(part1HalfSent) })
				<-r.Context().Done()
			default:
				// Hold parts 2 and 3 until pause cancels Run 1.
				<-r.Context().Done()
			}
			return
		}

		run2Mu.Lock()
		run2Ranges = append(run2Ranges, r.Header.Get("Range"))
		run2Mu.Unlock()
		require.Equal(t, `"multi-v1"`, r.Header.Get("If-Range"))
		_, _ = w.Write(payload[start : end+1])
	}))
	defer server.Close()

	destination := testDestination(t)
	ctx1, cancel1 := context.WithCancel(context.Background())
	run1ErrCh := make(chan error, 1)
	go func() {
		_, err := New(server.Client()).Download(ctx1, Request{
			URL: server.URL + "/video.m4s?sign=run1",
			Identity: ResourceIdentity{
				Key:          "media:multipart:video",
				ExpectedSize: int64(len(payload)),
			},
			ResumePolicy:    ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
			MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: 8, Threshold: 1},
		}, destination, func(progress Progress) {
			if progress.Kind == ProgressUpdate && progress.Downloaded >= 12 {
				select {
				case <-part0Done:
					select {
					case <-part1HalfSent:
						cancel1()
					default:
					}
				default:
				}
			}
		})
		run1ErrCh <- err
	}()

	<-part0Done
	<-part1HalfSent
	// Wait until part-000000 is finalized and part-000001.partial has 4 bytes,
	// or cancel1 already fired from the progress callback.
	partsDir := destination.TemporaryPath + ".multipart"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		info0, err0 := os.Stat(filepath.Join(partsDir, "part-000000"))
		info1, err1 := os.Stat(filepath.Join(partsDir, "part-000001.partial"))
		if err0 == nil && info0.Size() == 8 && err1 == nil && info1.Size() == 4 {
			cancel1()
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel1()

	err1 := <-run1ErrCh
	requireFetchErrorKind(t, err1, ErrorCanceled)
	require.DirExists(t, partsDir)
	require.FileExists(t, filepath.Join(partsDir, "part-000000"))
	require.FileExists(t, filepath.Join(partsDir, "part-000001.partial"))

	// Phase 2: resume with a brand new signed URL.
	phase.Store(2)
	var run2Events []Progress
	var run2EventsMu sync.Mutex
	result, err := New(server.Client()).Download(context.Background(), Request{
		URL: server.URL + "/video.m4s?sign=run2",
		Identity: ResourceIdentity{
			Key:          "media:multipart:video",
			ExpectedSize: int64(len(payload)),
		},
		ResumePolicy:    ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
		MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: 8, Threshold: 1},
	}, destination, func(progress Progress) {
		run2EventsMu.Lock()
		run2Events = append(run2Events, progress)
		run2EventsMu.Unlock()
	})
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
	require.Equal(t, sha256Hex(payload), result.SHA256)
	require.NoDirExists(t, partsDir)

	require.NotContains(t, run2Ranges, "bytes=0-7", "completed part 0 must not be redownloaded")
	require.Contains(t, run2Ranges, "bytes=12-15", "partial part 1 must resume from flushed byte offset")
	require.Contains(t, run2Ranges, "bytes=16-23")
	require.Contains(t, run2Ranges, "bytes=24-31")
	require.False(t, containsProgressKind(run2Events, ProgressReset), "resumed multipart must not reset progress")
	require.NotEmpty(t, run2Events)
	require.GreaterOrEqual(t, run2Events[0].Downloaded, int64(12))
}

func TestMultipartAlreadyAssembledTemporaryCompletesWithoutRedownload(t *testing.T) {
	payload := []byte("0123456789abcdef")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		require.Equal(t, "bytes=0-0", r.Header.Get("Range"))
		w.Header().Set("ETag", `"assembled-v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[:1])
	}))
	defer server.Close()

	destination := testDestination(t)
	require.NoError(t, os.WriteFile(destination.TemporaryPath, payload, 0o644))
	writeState(t, destination, resumeState{
		ResourceKey:       "media:assembled:video",
		SelectedURL:       server.URL + "/video.m4s?sign=old",
		ETag:              `"assembled-v1"`,
		Total:             int64(len(payload)),
		TotalKnown:        true,
		MultipartPartSize: 4,
	})

	result, err := New(server.Client()).Download(context.Background(), Request{
		URL:             server.URL + "/video.m4s?sign=new",
		Identity:        ResourceIdentity{Key: "media:assembled:video", ExpectedSize: int64(len(payload))},
		ResumePolicy:    ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
		MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: 4, Threshold: 1},
	}, destination, nil)
	require.NoError(t, err)
	require.True(t, result.Resumed)
	require.Equal(t, int32(1), requests.Load(), "already-assembled file should only require the 1-byte identity probe")
	require.Equal(t, sha256Hex(payload), result.SHA256)
}

func TestMultipartResumeResetsSafelyWhenValidatorOrPartSizeChanges(t *testing.T) {
	tests := []struct {
		name           string
		serverETag     string
		requestPartSz  int64
		savedPartSz    int64
		expectedStatus bool
	}{
		{name: "validator changed", serverETag: `"v2"`, requestPartSz: 4, savedPartSz: 4},
		{name: "part size changed", serverETag: `"v1"`, requestPartSz: 8, savedPartSz: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := []byte("0123456789abcdef")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var start, end int64
				_, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
				require.NoError(t, err)
				w.Header().Set("ETag", tt.serverETag)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(payload[start : end+1])
			}))
			defer server.Close()

			destination := testDestination(t)
			partsDir := destination.TemporaryPath + ".multipart"
			require.NoError(t, os.MkdirAll(partsDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(partsDir, "part-000000"), []byte("XXXX"), 0o600))
			writeState(t, destination, resumeState{
				ResourceKey:       "media:reset:video",
				SelectedURL:       server.URL + "/video.m4s?sign=old",
				ETag:              `"v1"`,
				Total:             int64(len(payload)),
				TotalKnown:        true,
				MultipartPartSize: tt.savedPartSz,
			})

			var events []Progress
			result, err := New(server.Client()).Download(context.Background(), Request{
				URL:             server.URL + "/video.m4s?sign=new",
				Identity:        ResourceIdentity{Key: "media:reset:video", ExpectedSize: int64(len(payload))},
				ResumePolicy:    ResumePolicy{Enabled: true, RestartWhenRangeIgnored: true},
				MultipartPolicy: MultipartPolicy{Enabled: true, PartSize: tt.requestPartSz, Threshold: 1},
			}, destination, func(progress Progress) {
				events = append(events, progress)
			})
			require.NoError(t, err)
			require.False(t, result.Resumed)
			require.True(t, containsProgressKind(events, ProgressReset))
			require.Equal(t, payload, mustReadFile(t, destination.TemporaryPath))
			require.NoDirExists(t, partsDir)
		})
	}
}

func TestProxyAwareTransportBypassAndSchemes(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")

	var mu sync.RWMutex
	useUpstream := true
	upstream := "http://127.0.0.1:7890"

	tr := NewProxyAwareTransport(func() (bool, string) {
		mu.RLock()
		defer mu.RUnlock()
		return useUpstream, upstream
	})

	mustReq := func(rawURL string) *http.Request {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		require.NoError(t, err)
		return req
	}

	// Loopback, .local, and RFC1918/link-local hosts must ALWAYS bypass upstream proxy.
	bypassURLs := []string{
		"http://localhost:8899/api",
		"http://sub.localhost:8080/x",
		"http://127.0.0.1:8899/api",
		"http://127.0.1.5/test",
		"http://[::1]:8899/api",
		"http://printer.local/status",
		"http://10.0.0.1/media.mp4",
		"http://172.16.0.1/media.mp4",
		"http://172.31.255.254/media.mp4",
		"http://192.168.1.50/media.mp4",
		"http://169.254.169.254/latest",
		"http://[::ffff:127.0.0.1]/local",
		"http://[::ffff:192.168.1.2]/lan",
	}
	for _, raw := range bypassURLs {
		got, err := tr.Proxy(mustReq(raw))
		require.NoError(t, err, raw)
		require.Nil(t, got, "expected direct bypass for %s", raw)
	}

	// Public hosts and adjacent non-RFC1918 IPs route through configured schemes.
	schemes := []string{
		"http://127.0.0.1:7890",
		"https://proxy.example:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://127.0.0.1:1081",
	}
	for _, schemeProxy := range schemes {
		mu.Lock()
		upstream = schemeProxy
		mu.Unlock()
		for _, target := range []string{
			"https://cdn.example.com/video.mp4",
			"http://172.15.0.1/video.mp4",
			"http://172.32.0.1/video.mp4",
		} {
			got, err := tr.Proxy(mustReq(target))
			require.NoError(t, err, schemeProxy)
			require.NotNil(t, got, schemeProxy)
			require.Equal(t, schemeProxy, got.String())
		}
	}

	// Dynamic disable falls back to fallbackProxyFromEnv (http.ProxyFromEnvironment by default).
	origFallback := fallbackProxyFromEnv
	t.Cleanup(func() { fallbackProxyFromEnv = origFallback })
	fallbackProxyFromEnv = func(req *http.Request) (*url.URL, error) {
		return &url.URL{Scheme: "http", Host: "127.0.0.1:9999"}, nil
	}
	mu.Lock()
	useUpstream = false
	mu.Unlock()
	got, err := tr.Proxy(mustReq("http://cdn.example.com/video.mp4"))
	require.NoError(t, err)
	require.Equal(t, &url.URL{Scheme: "http", Host: "127.0.0.1:9999"}, got)

	// Loopback still bypasses even when env fallback would return a proxy.
	got, err = tr.Proxy(mustReq("http://127.0.0.1:8080/local"))
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestNewWithProxyProviderDynamicToggleWithoutRecreatingClient(t *testing.T) {
	var proxy1Hits, proxy2Hits, directHits atomic.Int32

	proxy1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy1Hits.Add(1)
		w.Header().Set("ETag", `"p1"`)
		_, _ = w.Write([]byte("from-proxy-1"))
	}))
	defer proxy1.Close()

	proxy2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy2Hits.Add(1)
		w.Header().Set("ETag", `"p2"`)
		_, _ = w.Write([]byte("from-proxy-2"))
	}))
	defer proxy2.Close()

	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.Header().Set("ETag", `"direct"`)
		_, _ = w.Write([]byte("from-direct"))
	}))
	defer direct.Close()

	var mu sync.RWMutex
	useUpstream := true
	upstream := proxy1.URL

	client := NewWithProxyProvider(func() (bool, string) {
		mu.RLock()
		defer mu.RUnlock()
		return useUpstream, upstream
	})

	// 1. Public URL routes through proxy1.
	dest1 := testDestination(t)
	res1, err := client.Download(context.Background(), Request{
		URL: "http://media.example.invalid/a.bin",
	}, dest1, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("from-proxy-1"), mustReadFile(t, res1.TemporaryPath))
	require.Equal(t, int32(1), proxy1Hits.Load())

	// 2. Dynamically switch upstream proxy to proxy2 on the SAME fetch.Client.
	mu.Lock()
	upstream = proxy2.URL
	mu.Unlock()
	dest2 := testDestination(t)
	res2, err := client.Download(context.Background(), Request{
		URL: "http://media.example.invalid/b.bin",
	}, dest2, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("from-proxy-2"), mustReadFile(t, res2.TemporaryPath))
	require.Equal(t, int32(1), proxy2Hits.Load())

	// 3. Loopback target bypasses upstream proxy even while useUpstream=true.
	dest3 := testDestination(t)
	res3, err := client.Download(context.Background(), Request{
		URL: direct.URL + "/local.bin",
	}, dest3, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("from-direct"), mustReadFile(t, res3.TemporaryPath))
	require.Equal(t, int32(1), directHits.Load())
	require.Equal(t, int32(1), proxy2Hits.Load())

	// 4. Disable upstream proxy dynamically and confirm env fallback works on SAME client.
	origFallback := fallbackProxyFromEnv
	t.Cleanup(func() { fallbackProxyFromEnv = origFallback })
	proxy1URL, err := url.Parse(proxy1.URL)
	require.NoError(t, err)
	fallbackProxyFromEnv = func(req *http.Request) (*url.URL, error) {
		return proxy1URL, nil
	}
	mu.Lock()
	useUpstream = false
	mu.Unlock()
	dest4 := testDestination(t)
	res4, err := client.Download(context.Background(), Request{
		URL: "http://media.example.invalid/c.bin",
	}, dest4, nil)
	require.NoError(t, err)
	require.Equal(t, []byte("from-proxy-1"), mustReadFile(t, res4.TemporaryPath))
	require.Equal(t, int32(2), proxy1Hits.Load())
}
