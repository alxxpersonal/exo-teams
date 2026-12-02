package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// withAssignmentsBaseURL redirects assignmentsBaseURL to the given httptest
// server for the duration of the test and restores it in a cleanup hook.
func withAssignmentsBaseURL(t *testing.T, srv *httptest.Server) {
	t.Helper()
	orig := assignmentsBaseURL
	assignmentsBaseURL = srv.URL
	t.Cleanup(func() { assignmentsBaseURL = orig })
}

// --- Submission Resource Helpers ---

func TestEncodeSharingURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "simple sharepoint url",
			in:   "https://tenant.sharepoint.com/sites/foo/Shared%20Documents/bar",
			want: "u!aHR0cHM6Ly90ZW5hbnQuc2hhcmVwb2ludC5jb20vc2l0ZXMvZm9vL1NoYXJlZCUyMERvY3VtZW50cy9iYXI",
		},
		{
			name: "padding trimmed",
			in:   "a",
			want: "u!YQ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := encodeSharingURL(tc.in)
			if got != tc.want {
				t.Errorf("encodeSharingURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestExtractDriveIDFromGraphURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "full drives items path",
			in:   "https://graph.microsoft.com/v1.0/drives/b!abc123/items/01XYZ",
			want: "b!abc123",
		},
		{
			name: "drives with nothing after id",
			in:   "https://graph.microsoft.com/v1.0/drives/b!abc123",
			want: "b!abc123",
		},
		{
			name: "no drives segment",
			in:   "https://graph.microsoft.com/v1.0/sites/foo",
			want: "",
		},
		{
			name: "empty",
			in:   "",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractDriveIDFromGraphURL(tc.in)
			if got != tc.want {
				t.Errorf("extractDriveIDFromGraphURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// --- Submission Uploads ---

func TestUploadSubmissionResource_RegistersFileWithAssignmentsType(t *testing.T) {
	const submissionPath = "/classes/class-1/assignments/assignment-1/submissions/submission-1"

	var uploaded string
	var registered struct {
		Resource map[string]string `json:"resource"`
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + submissionPath:
			_, _ = io.WriteString(w, `{"resourcesFolderUrl":"https://tenant.sharepoint.com/sites/class/submissions"}`)
		case "GET /shares/" + encodeSharingURL("https://tenant.sharepoint.com/sites/class/submissions") + "/driveItem":
			_, _ = io.WriteString(w, `{"id":"folder-1","parentReference":{"driveId":"drive-1"}}`)
		case "PUT /drives/drive-1/items/folder-1:/report.pdf:/content":
			b, _ := io.ReadAll(r.Body)
			uploaded = string(b)
			_, _ = io.WriteString(w, `{"id":"item-1","name":"report.pdf"}`)
		case "POST " + submissionPath + "/resources":
			if got := r.Header.Get("Authorization"); got != "Bearer test-assignments-token" {
				t.Errorf("auth = %q, want assignments token", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&registered); err != nil {
				t.Errorf("decoding resource body: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"resource-1","resource":{"displayName":"report.pdf"}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	gc, srv := newTestGraphClient(handler)
	gc.assignmentsToken = "test-assignments-token"
	defer srv.Close()
	withGraphBaseURL(t, srv)
	withAssignmentsBaseURL(t, srv)

	resource, err := gc.UploadSubmissionResource(context.Background(), "class-1", "assignment-1", "submission-1", "report.pdf", []byte("report-bytes"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resource.ID != "resource-1" {
		t.Errorf("resource id = %q, want resource-1", resource.ID)
	}
	if uploaded != "report-bytes" {
		t.Errorf("uploaded bytes = %q, want report-bytes", uploaded)
	}

	want := map[string]string{
		"@odata.type": "#microsoft.education.assignments.api.educationFileResource",
		"displayName": "report.pdf",
		"fileUrl":     srv.URL + "/drives/drive-1/items/item-1",
	}
	for key, value := range want {
		if got := registered.Resource[key]; got != value {
			t.Errorf("resource[%q] = %q, want %q", key, got, value)
		}
	}
}
