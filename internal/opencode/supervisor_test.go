package opencode

import "testing"

func TestPortFromURL(t *testing.T) {
	t.Parallel()
	port, err := portFromURL("http://127.0.0.1:4096")
	if err != nil || port != 4096 {
		t.Fatalf("port=%d err=%v", port, err)
	}
}

func TestHostFromURL(t *testing.T) {
	t.Parallel()
	host, err := hostFromURL("http://127.0.0.1:4096")
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("host=%q err=%v", host, err)
	}
}
