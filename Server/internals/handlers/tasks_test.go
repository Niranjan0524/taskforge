package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	storage "github.com/Niranjan0524/taskforge/server/internals/Storage"
	"github.com/gin-gonic/gin"
)

type testStore struct {
	storage.Storage
	last storage.Task
	err  error
}

func (s *testStore) CreateTask(_ context.Context, task storage.Task) error {
	s.last = task
	return s.err
}
func (s *testStore) DeleteTask(context.Context, string) error { return s.err }
func (s *testStore) CancelTask(context.Context, string) error { return s.err }

func request(router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	return rec
}

func TestCreateValidationAndRetryDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &testStore{}
	router := gin.New()
	router.POST("/api/task", CreateTask(store))
	tests := []struct {
		body    string
		status  int
		retries int
	}{
		{`{"type":"checksum","payload":{"text":"abc"},"priority":5,"max_retries":0}`, 201, 0},
		{`{"type":"custom","payload":{},"priority":0}`, 201, 3},
		{`{"type":"checksum","payload":{}}`, 400, 0},
		{`{"type":"unknown","payload":{}}`, 400, 0},
		{`{"type":"custom","payload":{},"priority":11}`, 400, 0},
		{`{"type":"custom","payload":{},"max_retries":-1}`, 400, 0},
		{`{"type":"custom","payload":{"duration_ms":-10}}`, 400, 0},
		{`{"type":"custom","payload":{"fail":"yes"}}`, 400, 0},
	}
	for _, tc := range tests {
		resp := request(router, http.MethodPost, "/api/task", tc.body)
		if resp.Code != tc.status {
			t.Errorf("%s: got %d (%s), want %d", tc.body, resp.Code, resp.Body, tc.status)
		}
		if tc.status == 201 && store.last.MaxRetries != tc.retries {
			t.Errorf("got max_retries=%d, want %d", store.last.MaxRetries, tc.retries)
		}
	}
}
func TestDeleteCancelReturnErrorOnce(t *testing.T) {
	store := &testStore{err: storage.ErrConflict}
	router := gin.New()
	router.DELETE("/api/tasks/:id", DeleteTask(store))
	router.DELETE("/api/tasks/cancel/:id", CancelTask(store))
	for _, path := range []string{"/api/tasks/111", "/api/tasks/cancel/111"} {
		r := request(router, http.MethodDelete, path, "")
		if r.Code != 409 || strings.Contains(r.Body.String(), "deleted") || strings.Contains(r.Body.String(), "cancelled") {
			t.Fatalf("bad error response: %d %s", r.Code, r.Body)
		}
	}
	store.err = storage.ErrNotFound
	if r := request(router, http.MethodDelete, "/api/tasks/111", ""); r.Code != 404 {
		t.Fatalf("not found: %d", r.Code)
	}
}
