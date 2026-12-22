package main

import (
	"io"
	"log"
	"os"
	"os/exec"
	"time"
)

// `botfingers serve` runs the server as a child and starts it anew when the botfingers program on disk is replaced, so
// that an update needs no restart of the service, which would end the iPad's mirroring: UxPlay is left alone. Rename
// the running program and put the new one in its place.

const workerEnv = "BOTFINGERS_SERVE_CHILD" // set for the child, which ends when its stdin closes

var reloadEvery = time.Second

type stamp struct {
	at   time.Time
	size int64
}

func stampOf(exe string) stamp {
	st, err := os.Stat(exe)
	if err != nil {
		return stamp{} // between the rename and the new file
	}
	return stamp{st.ModTime(), st.Size()}
}

// superviseServe runs exe with args until it ends by itself or stop fires; the exit code is the server's.
func superviseServe(exe string, args []string, stop <-chan os.Signal) int {
	for {
		running := stampOf(exe)
		cmd := exec.Command(exe, args...)
		cmd.Env = append(os.Environ(), workerEnv+"=1")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		in, err := cmd.StdinPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			log.Printf("serve: %v", err)
			return 1
		}
		ended := make(chan struct{})
		go func() { cmd.Wait(); close(ended) }()
		end := func(most time.Duration) { // it finishes the call it is in, and stops the daemon
			in.Close()
			select {
			case <-ended:
			case <-time.After(most):
				cmd.Process.Kill()
				<-ended
			}
		}
		for last, refused := running, (stamp{}); ; {
			select {
			case <-stop:
				end(10 * time.Second) // the service manager waits 15 s
				return 0
			case <-ended:
				return cmd.ProcessState.ExitCode()
			case <-time.After(reloadEvery):
			}
			now := stampOf(exe)
			settled := now == last // else it is still being copied
			last = now
			if now == running || now == (stamp{}) || now == refused || !settled {
				continue
			}
			if err := exec.Command(exe, "help").Run(); err != nil {
				log.Printf("serve: the new %s does not run, keeping the old one: %v", exe, err)
				refused = now
				continue
			}
			log.Printf("serve: %s was replaced, starting the new one", exe)
			end(2 * time.Minute)
			break
		}
	}
}

// stdinClosed ends when the parent asks the server to finish, or is gone.
func stdinClosed() <-chan struct{} {
	c := make(chan struct{})
	go func() { io.Copy(io.Discard, os.Stdin); close(c) }()
	return c
}
