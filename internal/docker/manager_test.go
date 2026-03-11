package docker

import "testing"

func TestInferState(t *testing.T) {
	tests := []struct {
		status string
		want   string
	}{
		{status: "Up 3 minutes", want: "running"},
		{status: "Exited (0) 2 hours ago", want: "exited"},
		{status: "Restarting (1) 8 seconds ago", want: "restarting"},
		{status: "Created", want: "created"},
		{status: "Paused", want: "paused"},
		{status: "Something Else", want: "unknown"},
	}

	for _, test := range tests {
		if got := inferState(test.status); got != test.want {
			t.Fatalf("inferState(%q) = %q, want %q", test.status, got, test.want)
		}
	}
}
