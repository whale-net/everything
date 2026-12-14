package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func htmxRequest(method, target string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Header.Set("HX-Request", "true")
	return r
}

// testForm renders a single input carrying the typed value and its error.
func testForm(value, fieldErr string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := fmt.Fprintf(w, `<form id="f"><input name="name" value="%s"/><p class="text-error">%s</p></form>`,
			html.EscapeString(value), html.EscapeString(fieldErr))
		return err
	})
}

func TestRenderFormWithErrors_Returns200FormWithInputKept(t *testing.T) {
	w := httptest.NewRecorder()
	renderFormWithErrors(w, htmxRequest(http.MethodPost, "/form"), testForm("my typed name", "Name is taken"), "Could not save")

	assert.Equal(t, http.StatusOK, w.Code, "htmx 4 swaps error statuses; the form must come back as 200")
	body := w.Body.String()
	assert.Contains(t, body, `value="my typed name"`)
	assert.Contains(t, body, "Name is taken")
	assert.Empty(t, w.Header().Get("HX-Reswap"), "the re-rendered form must swap in")
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Could not save")
}

func TestRenderFormWithErrors_NoMessageNoToast(t *testing.T) {
	w := httptest.NewRecorder()
	renderFormWithErrors(w, htmxRequest(http.MethodPost, "/form"), testForm("x", "bad"), "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, w.Header().Get("HX-Trigger"))
}

func TestPermissionDenied_ToastNamesPermission(t *testing.T) {
	st, err := status.New(codes.PermissionDenied, "denied").WithDetails(&errdetails.ErrorInfo{
		Reason:   "MISSING_ROLE",
		Metadata: map[string]string{"role": "manman-admin"},
	})
	require.NoError(t, err)
	wrapped := fmt.Errorf("stop session: %w", st.Err())

	w := httptest.NewRecorder()
	writeActionResult(w, htmxRequest(http.MethodPost, "/stop"), wrapped, "stop this deployment", "Stopped")

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "none", w.Header().Get("HX-Reswap"))
	trigger := w.Header().Get("HX-Trigger")
	assert.Contains(t, trigger, "You don't have permission to stop this deployment (requires manman-admin).")
	assert.Contains(t, trigger, `"type":"error"`)
}

func TestPermissionDenied_WithoutDetailsNamesAction(t *testing.T) {
	msg, ok := permissionDeniedMessage(status.Error(codes.PermissionDenied, "nope"), "restart this deployment")
	require.True(t, ok)
	assert.Equal(t, "You don't have permission to restart this deployment.", msg)

	_, ok = permissionDeniedMessage(status.Error(codes.NotFound, "gone"), "restart")
	assert.False(t, ok)
	_, ok = permissionDeniedMessage(errors.New("plain"), "restart")
	assert.False(t, ok)
}

func TestActionErrorMessage_NonPermission(t *testing.T) {
	assert.Equal(t, "Could not deploy: server is offline",
		actionErrorMessage(status.Error(codes.FailedPrecondition, "server is offline"), "deploy"))
	assert.Equal(t, "Could not deploy: the control API did not answer. Try again.",
		actionErrorMessage(errors.New("dial tcp: refused"), "deploy"))
}

func TestWriteActionResult_SuccessToastNoSwap(t *testing.T) {
	w := httptest.NewRecorder()
	writeActionResult(w, htmxRequest(http.MethodPost, "/restart"), nil, "restart", "Restart requested")
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Contains(t, w.Header().Get("HX-Trigger"), "Restart requested")
	assert.Contains(t, w.Header().Get("HX-Trigger"), `"type":"success"`)
	assert.Empty(t, w.Body.String())
}

// Converted helpers must never let an htmx-issued error body swap in.
func TestConvertedHelpers_NeverSwapErrorBody(t *testing.T) {
	cases := map[string]func(w http.ResponseWriter, r *http.Request){
		"writeHTMXError": func(w http.ResponseWriter, r *http.Request) {
			writeHTMXError(w, r, http.StatusBadGateway, "upstream down")
		},
		"writeEditorToastError": func(w http.ResponseWriter, r *http.Request) {
			writeEditorToastError(w, r, http.StatusBadRequest, "draft unreadable")
		},
		"writeEditorLoadError": func(w http.ResponseWriter, r *http.Request) {
			writeEditorLoadError(w, r, "load failed")
		},
		"writeActionResult": func(w http.ResponseWriter, r *http.Request) {
			writeActionResult(w, r, status.Error(codes.Unavailable, "x"), "deploy", "ok")
		},
		"requireLiveTopics": func(w http.ResponseWriter, _ *http.Request) {
			requireLiveTopics(w, nil, "no topics")
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			fn(w, htmxRequest(http.MethodPost, "/x"))
			require.GreaterOrEqual(t, w.Code, 400)
			assert.Equal(t, "none", w.Header().Get("HX-Reswap"), "error body would replace the swap target under htmx 4")
		})
	}
}

func TestWriteHTMXError_HTMXGetsToast_PlainRequestGetsBody(t *testing.T) {
	w := httptest.NewRecorder()
	writeHTMXError(w, htmxRequest(http.MethodPost, "/x"), http.StatusConflict, "already running")
	assert.Contains(t, w.Header().Get("HX-Trigger"), "already running")

	w = httptest.NewRecorder()
	writeHTMXError(w, httptest.NewRequest(http.MethodPost, "/x", nil), http.StatusConflict, "already running")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Empty(t, w.Header().Get("HX-Trigger"))
	assert.Equal(t, "already running", strings.TrimSpace(w.Body.String()))
}
