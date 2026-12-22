package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain: the test program plays the server too: it notes that it started and ends when its stdin closes.
func TestMain(m *testing.M) {
	if os.Getenv(workerEnv) != "" {
		f, _ := os.OpenFile(os.Args[1], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, "start")
		io.Copy(io.Discard, os.Stdin)
		fmt.Fprintln(f, "end")
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == "help" {
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestServeStartsAnewWhenTheProgramIsReplaced(t *testing.T) {
	reloadEvery = 50 * time.Millisecond
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe, notes := filepath.Join(dir, "serve.exe"), filepath.Join(dir, "notes")
	if err := os.WriteFile(exe, self, 0o700); err != nil {
		t.Fatal(err)
	}
	expect := func(want string) {
		t.Helper()
		got := ""
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(notes)
			if got = strings.Join(strings.Fields(string(b)), " "); got == want {
				return
			}
		}
		t.Fatalf("got %q, want %q", got, want)
	}
	replace := func(old string, b []byte) {
		t.Helper()
		if err := os.Rename(exe, filepath.Join(dir, old)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, b, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stop, code := make(chan os.Signal, 1), make(chan int, 1)
	go func() { code <- superviseServe(exe, []string{notes}, stop) }()
	expect("start")
	replace("1.exe", []byte("not a program"))
	time.Sleep(time.Second)
	expect("start") // the old one goes on
	replace("2.exe", append(self, 0))
	expect("start end start")
	stop <- os.Interrupt
	if c := <-code; c != 0 {
		t.Errorf("exit code %d", c)
	}
	expect("start end start end")
}
