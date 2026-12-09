package app

import (
	"encoding/json"
	"os"
	"testing"
)

func TestWriteWebReady(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	if err := writeWebReady(int(w.Fd()), "http://127.0.0.1:4321/", "tok"); err != nil {
		t.Fatalf("writeWebReady: %v", err)
	}
	// writeWebReady owns and closes the descriptor it was handed.
	var got map[string]string
	if err := json.NewDecoder(r).Decode(&got); err != nil {
		t.Fatalf("ready line is not valid JSON: %v", err)
	}
	if got["url"] != "http://127.0.0.1:4321/" || got["token"] != "tok" {
		t.Fatalf("ready line = %v", got)
	}
}

func TestWriteWebReadyRefusesStdStreams(t *testing.T) {
	for _, fd := range []int{-1, 0, 1, 2} {
		if err := writeWebReady(fd, "http://127.0.0.1:1/", "tok"); err == nil {
			t.Fatalf("writeWebReady(%d) should fail", fd)
		}
	}
}
