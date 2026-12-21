package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// botfingers: every board command is logged next to the frames UxPlay's keeper saves (frames/<yyyyMMdd-HH>/
// touch.log, "<unix ms> <command>"), so `botfingers timeline` can show what the screen did after each touch.

var trace struct {
	sync.Mutex
	dir string
}

func traceTo(dir string) {
	trace.Lock()
	trace.dir = dir
	trace.Unlock()
}

func traceLine(line string) {
	trace.Lock()
	defer trace.Unlock()
	if trace.dir == "" {
		return
	}
	now := time.Now()
	hour := filepath.Join(trace.dir, now.Format("20060102-15"))
	if os.MkdirAll(hour, 0o755) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(hour, "touch.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%d %s\n", now.UnixMilli(), line)
	f.Close()
}
