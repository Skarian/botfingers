package mirror

import (
	"net"
	"os"
	"testing"
)

func TestHasConnection(t *testing.T) {
	const out = "  TCP    0.0.0.0:53383   0.0.0.0:0   LISTENING   64624\r\n  TCP    10.0.0.2:53383   10.0.0.3:50766   ESTABLISHED   64624\r\n"
	if !hasConnection(out, 64624) || hasConnection(out, 6462) || hasConnection(out[:60], 64624) {
		t.Error("netstat misread")
	}
}

func TestLastClient(t *testing.T) {
	const a, b = "connection request from Ann’s iPad (new) (iPad13,1) with deviceID = C2:00:00:00:17:2E\r\n\r\n", "connection request from Bo (iPhone17,1) with deviceID = (no DeviceID)\n"
	if got := lastClient("x\n" + a + "Client identified\n"); got != (Client{"Ann’s iPad (new)", "iPad13,1", "C2:00:00:00:17:2E"}) {
		t.Errorf("%+v", got)
	}
	if got := lastClient(a + b); got != (Client{"Bo", "iPhone17,1", ""}) {
		t.Errorf("%+v", got)
	}
	if got := lastClient("nobody"); got != (Client{}) {
		t.Errorf("%+v", got)
	}
}

// An iPad on IPv6 was taken for one that had stopped mirroring.
func TestConnectedOverIPv6(t *testing.T) {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	c, err := net.Dial("tcp6", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !connectedTo(os.Getpid()) {
		t.Error("an IPv6 connection was not seen")
	}
}
