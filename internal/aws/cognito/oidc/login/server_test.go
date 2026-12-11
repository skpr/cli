package login

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestHandleCallback(t *testing.T) {
	server := NewServer("http://localhost:8080")

	_, shutdown := context.WithCancel(context.Background())

	handler := server.handleLoginCallback(context.Background(), func() {}, shutdown)

	request := httptest.NewRequest("GET", "/?code=123456&state=789&error=ERROR_TEST&error_description=ERROR_DESCRIPTION", nil)
	response := httptest.NewRecorder()

	// Execute the callback handler.
	handler(response, request)

	// Check that the response fields were set.
	assert.Equal(t, "123456", server.Response.Code)
	assert.Equal(t, "789", server.Response.State)
	assert.Equal(t, "ERROR_TEST", server.Response.Error)
	assert.Equal(t, "ERROR_DESCRIPTION", server.Response.ErrorDescription)
}

func TestRunWithInvalidCallback(t *testing.T) {
	tests := []struct {
		name     string
		callback string
	}{
		{
			name:     "callback not provided",
			callback: "",
		},
		{
			name:     "callback without a port",
			callback: "http://localhost",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := NewServer(test.callback)

			_, ready := context.WithCancel(context.Background())
			defer ready()

			// This must fail immediately. Previously the command would wait for
			// a callback which was never going to arrive.
			_, err := server.Run(context.Background(), ready)
			assert.ErrorContains(t, err, "callback URL must include a host and a port")
		})
	}
}

func TestRunWithoutCallback(t *testing.T) {
	server := NewServer("http://localhost:11219")

	// The identity provider does not redirect back to us unless our callback
	// URL has been registered, so we must not wait forever.
	server.CallbackTimeout = 250 * time.Millisecond

	_, ready := context.WithCancel(context.Background())
	defer ready()

	_, err := server.Run(context.Background(), ready)
	assert.ErrorIs(t, err, ErrCallbackTimeout)
}

func TestHandleCallbackSuccess(t *testing.T) {
	server := NewServer("http://localhost:8080")

	var handled Response

	server.HandleResponse = func(_ context.Context, resp Response) error {
		handled = resp
		return nil
	}

	_, shutdown := context.WithCancel(context.Background())

	handler := server.handleLoginCallback(context.Background(), func() {}, shutdown)

	request := httptest.NewRequest("GET", "/?code=123456&state=789", nil)
	response := httptest.NewRecorder()

	handler(response, request)

	assert.Equal(t, Response{Code: "123456", State: "789"}, handled)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), "Login Successful")
}

func TestHandleCallbackFailed(t *testing.T) {
	server := NewServer("http://localhost:8080")

	server.HandleResponse = func(_ context.Context, _ Response) error {
		return errors.New("unexpected state")
	}

	_, shutdown := context.WithCancel(context.Background())

	handler := server.handleLoginCallback(context.Background(), func() {}, shutdown)

	request := httptest.NewRequest("GET", "/?code=123456&state=789", nil)
	response := httptest.NewRecorder()

	handler(response, request)

	// The browser must not tell the developer they are logged in when the
	// login could not be completed.
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	assert.Contains(t, response.Body.String(), "Login Failed")
	assert.NotContains(t, response.Body.String(), "Login Successful")
	assert.NotContains(t, response.Body.String(), "123456")
}

func TestRunReturnsHandleResponseError(t *testing.T) {
	server := NewServer("http://localhost:11220")

	// Completing the login takes longer than the callback timeout, which must
	// not fire once the callback has been received.
	server.CallbackTimeout = 100 * time.Millisecond

	server.HandleResponse = func(_ context.Context, _ Response) error {
		time.Sleep(300 * time.Millisecond)
		return errors.New("failed to login with code")
	}

	ctxReady, ready := context.WithCancel(context.Background())
	defer ready()

	type result struct {
		resp Response
		err  error
	}

	done := make(chan result, 1)

	go func() {
		resp, err := server.Run(context.Background(), ready)
		done <- result{resp, err}
	}()

	<-ctxReady.Done()

	resp, err := http.Get("http://localhost:11220/?code=123456&state=789")
	assert.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.NoError(t, resp.Body.Close())

	got := <-done
	assert.EqualError(t, got.err, "failed to login with code")
	assert.Equal(t, "123456", got.resp.Code)
}

func TestRunCancelled(t *testing.T) {
	server := NewServer("http://localhost:11221")

	ctx, cancel := context.WithCancel(context.Background())

	ctxReady, ready := context.WithCancel(context.Background())
	defer ready()

	done := make(chan error, 1)

	go func() {
		_, err := server.Run(ctx, ready)
		done <- err
	}()

	<-ctxReady.Done()

	// The login command cancels this context when it gives up, which must
	// stop the server rather than wait for the callback timeout.
	cancel()

	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(ShutdownTimeout):
		t.Fatal("server did not stop when its context was cancelled")
	}
}
