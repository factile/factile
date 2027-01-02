package uibridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
)

type materialReader struct {
	fakeReader
	calls int
	err   error
}

func TestMaterialReaderAccessLoss(t *testing.T) {
	// Concurrent graph and validation calls can lose access while a record
	// is on screen. Keep their status consistent with the denied read.
	for code, want := range map[string]int{
		factile.ErrAuthRequired:      http.StatusUnauthorized,
		factile.ErrPermissionDenied:  http.StatusForbidden,
		factile.ErrEntitlementDenied: http.StatusForbidden,
		factile.ErrSourceNotFound:    http.StatusNotFound,
	} {
		if got := errorStatus(factile.NewError(code, "unavailable")); got != want {
			t.Errorf("%s: got %d, want %d", code, got, want)
		}
	}
}

func (m *materialReader) FetchRecordFile(_ context.Context, input factile.MaterialFileInput) ([]byte, error) {
	m.calls++
	if input.File != "guide.pdf" || input.View != "reports" {
		return nil, factile.NewError("invalid", "wrong selection")
	}
	return []byte("a\x00b"), m.err
}

func TestMaterialBrowserBoundary(t *testing.T) {
	const root = "http://127.0.0.1:1234"
	const body = `{"path":"/m","file":"guide.pdf","view":"reports","source_revision":"r1","record_revision":"r2","material_id":"mat_a","material_version":"ver_a"}`
	reader := &materialReader{}
	handler := NewHandler(reader, Options{})
	post := func(host, origin, data string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, host+APIPrefix+"/reader/material-file", strings.NewReader(data))
		request.Header.Set("Origin", origin)
		request.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, request)
		return out
	}
	for _, response := range []*httptest.ResponseRecorder{
		post(root, "", body), post(root, "https://other.test", body),
		post("http://other.test:1234", "http://other.test:1234", body),
		post(root, root, body+"{}"), post(root, root, `{"source_uri":"factile://other/test"}`),
	} {
		if response.Code < 400 || reader.calls != 0 {
			t.Fatal("untrusted request reached file retrieval")
		}
	}
	response := post(root, root, body)
	if reader.calls != 1 || response.Body.String() != "a\x00b" || response.Header().Get("Content-Disposition") != "attachment" ||
		response.Header().Get("Content-Type") != "application/octet-stream" || response.Header().Get("Content-Length") != "3" ||
		response.Header().Get("X-Content-Type-Options") != "nosniff" || response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(response)
	}
	reader.err = factile.NewError(factile.ErrPermissionDenied, "private storage detail")
	response = post(root, root, body)
	if response.Code != http.StatusForbidden || strings.Contains(response.Body.String(), "private") {
		t.Fatal(response)
	}
	handler = NewHandler(fakeReader{}, Options{})
	if post(root, root, body).Code != http.StatusNotImplemented {
		t.Fatal("missing capability")
	}
}
