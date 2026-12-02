package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alxxpersonal/exo-teams/internal/auth"
)

// --- Submit Fixtures ---

// rewriteTransport sends every request to the test server, whatever host the
// command asked for, so no test request can reach a live endpoint.
type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

// RoundTrip redirects the request to the test server.
func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = rt.target.Scheme
	req.URL.Host = rt.target.Host
	return rt.base.RoundTrip(req)
}

// submitFixture serves one class with one assignment and records the requests
// that change the submission, in the order they arrive.
type submitFixture struct {
	status       string // submission status before the command runs
	rejectAttach bool   // answer the attach request with a 400
	writes       []string
}

func (f *submitFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const submission = "/api/v1.0/edu/classes/class-1/assignments/assignment-1/submissions/submission-1"

	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	}

	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1.0/edu/me/classes":
		_, _ = io.WriteString(w, `{"value":[{"id":"class-1","name":"Example Class"}]}`)
	case "GET /api/v1.0/edu/classes/class-1/assignments":
		_, _ = io.WriteString(w, `{"value":[{"id":"assignment-1","displayName":"Example Report"}]}`)
	case "GET /api/v1.0/edu/classes/class-1/assignments/assignment-1/submissions":
		_, _ = io.WriteString(w, `{"value":[{"id":"submission-1","status":"`+f.status+`"}]}`)
	case "GET " + submission:
		_, _ = io.WriteString(w, `{"resourcesFolderUrl":"https://graph.microsoft.com/v1.0/drives/drive-1/items/folder-1"}`)
	case "GET /v1.0/drives/drive-1/items/folder-1":
		_, _ = io.WriteString(w, `{"id":"folder-1","parentReference":{"driveId":"drive-1"}}`)
	case "PUT /v1.0/drives/drive-1/items/folder-1:/report.pdf:/content":
		_, _ = io.WriteString(w, `{"id":"item-1","name":"report.pdf"}`)
	case "POST " + submission + "/resources":
		if f.rejectAttach {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"resource-1"}`)
	case "POST " + submission + "/SetUpResourcesFolder", "POST " + submission + "/unsubmit", "POST " + submission + "/submit":
		_, _ = io.WriteString(w, `{}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// runSubmit runs the submit command for filePath against the fixture, with
// throwaway tokens in a temporary home directory.
func runSubmit(t *testing.T, f *submitFixture, filePath string) error {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parsing server url: %v", err)
	}

	orig := http.DefaultTransport
	http.DefaultTransport = rewriteTransport{target: target, base: orig}
	t.Cleanup(func() { http.DefaultTransport = orig })

	t.Setenv("HOME", t.TempDir())
	if err := auth.Save(&auth.Tokens{
		Skype:       "test-skype",
		ChatSvcAgg:  "test-chatsvcagg",
		Teams:       "test-teams",
		Graph:       "test-graph",
		Assignments: "test-assignments",
	}); err != nil {
		t.Fatalf("saving test tokens: %v", err)
	}

	cmd := submitCmd()
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs([]string{"example class", "example report", "--file", filePath})
	return cmd.ExecuteContext(context.Background())
}

// writeReport creates a local file to submit and returns its path.
func writeReport(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("report-bytes"), 0600); err != nil {
		t.Fatalf("writing report: %v", err)
	}
	return path
}

// --- Submit ---

func TestSubmitFile_RequestOrder(t *testing.T) {
	tests := []struct {
		name   string
		status string
		want   []string
	}{
		{
			name:   "open submission is submitted directly",
			status: "working",
			want:   []string{"POST SetUpResourcesFolder", "PUT content", "POST resources", "POST submit"},
		},
		{
			name:   "submitted one is reopened before attaching and turned in again",
			status: "submitted",
			want:   []string{"POST unsubmit", "POST SetUpResourcesFolder", "PUT content", "POST resources", "POST submit"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &submitFixture{status: tt.status}
			if err := runSubmit(t, f, writeReport(t)); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !slices.Equal(f.writes, tt.want) {
				t.Errorf("writes = %q, want %q", f.writes, tt.want)
			}
		})
	}
}

func TestSubmitFile_MissingFileLeavesSubmissionTurnedIn(t *testing.T) {
	f := &submitFixture{status: "submitted"}
	err := runSubmit(t, f, filepath.Join(t.TempDir(), "missing.pdf"))
	if err == nil {
		t.Fatal("expected error for a missing file")
	}
	if len(f.writes) != 0 {
		t.Errorf("writes = %q, want none", f.writes)
	}
}

func TestSubmitFile_FailedAttachReportsReopenedSubmission(t *testing.T) {
	f := &submitFixture{status: "submitted", rejectAttach: true}
	err := runSubmit(t, f, writeReport(t))
	if err == nil {
		t.Fatal("expected error for a rejected attach request")
	}
	if !strings.Contains(err.Error(), "may no longer be turned in") {
		t.Errorf("error = %q, want it to report the reopened submission", err)
	}
	if slices.Contains(f.writes, "POST submit") {
		t.Errorf("writes = %q, want no submit after a failed attach", f.writes)
	}
}
