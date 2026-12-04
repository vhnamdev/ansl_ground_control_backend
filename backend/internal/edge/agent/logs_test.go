package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// miniNATS is just enough of the NATS wire protocol (exact-subject SUB/PUB) to
// run the agent over a real nats.Conn; the repo has no nats-server dependency.
type miniNATS struct {
	mu   sync.Mutex
	subs map[string][]*miniSub
}
type miniSub struct {
	c   net.Conn
	sid string
}

func startMiniNATS(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	b := &miniNATS{subs: map[string][]*miniSub{}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go b.serve(c)
		}
	}()
	return "nats://" + l.Addr().String()
}

func (b *miniNATS) serve(c net.Conn) {
	defer c.Close()
	var wmu sync.Mutex
	fmt.Fprint(c, `INFO {"server_id":"mini","version":"2.10.0","proto":1,"headers":true,"max_payload":1048576}`+"\r\n")
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
		case f[0] == "PING":
			wmu.Lock()
			fmt.Fprint(c, "PONG\r\n")
			wmu.Unlock()
		case f[0] == "SUB":
			b.mu.Lock()
			b.subs[f[1]] = append(b.subs[f[1]], &miniSub{c: &lockedConn{c, &wmu}, sid: f[len(f)-1]})
			b.mu.Unlock()
		case f[0] == "PUB":
			var n int
			fmt.Sscan(f[len(f)-1], &n)
			payload := make([]byte, n+2)
			if _, err := io.ReadFull(r, payload); err != nil {
				return
			}
			b.mu.Lock()
			for _, s := range b.subs[f[1]] {
				fmt.Fprintf(s.c, "MSG %s %s %d\r\n%s", f[1], s.sid, n, payload)
			}
			b.mu.Unlock()
		}
	}
}

type lockedConn struct {
	net.Conn
	mu *sync.Mutex
}

func (l *lockedConn) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Conn.Write(p)
}

type logStub struct {
	adapter.Adapter
	data []byte
}

func (s logStub) ListVehicleLogs(_ context.Context, on func(adapter.VehicleLog, int)) ([]adapter.VehicleLog, error) {
	return nil, adapter.ErrLogUnsupported
}
func (s logStub) DownloadVehicleLog(_ context.Context, e adapter.VehicleLog, write func(uint64, []byte) error) error {
	for ofs := 0; ofs < len(s.data); ofs += 90 {
		if err := write(uint64(ofs), s.data[ofs:min(ofs+90, len(s.data))]); err != nil {
			return err
		}
	}
	return nil
}

// Regression: chunks used to be replies to one request, so only the first
// reached the server. They now stream on robot.<id>.vlog.data.<download_id>.
func TestVehicleLogDownloadStreamsEveryChunk(t *testing.T) {
	url := startMiniNATS(t)
	want := make([]byte, 90*40+13)
	for i := range want {
		want[i] = byte(i*7 + 3)
	}
	robot, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer robot.Close()
	srv, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	a := New(Config{RobotID: "ugv-201"}, slog.New(slog.DiscardHandler), logStub{data: want})
	a.nc = robot

	sub, err := srv.SubscribeSync(urp.Subject("ugv-201", urp.SuffixVehicleLogDataStream("dl1")))
	if err != nil {
		t.Fatal(err)
	}
	srv.Flush()
	b, _ := proto.Marshal(&urpv1.VehicleLogDownloadRequest{DownloadId: "dl1", Log: &urpv1.VehicleLogEntry{LogId: 7, SizeBytes: uint64(len(want))}})
	a.onVehicleLogDownload(&nats.Msg{Data: b})

	got, chunks := make([]byte, len(want)), 0
	for {
		m, err := sub.NextMsg(5 * time.Second)
		if err != nil {
			t.Fatalf("after %d chunks: %v", chunks, err)
		}
		var c urpv1.VehicleLogDownloadChunk
		if err := proto.Unmarshal(m.Data, &c); err != nil {
			t.Fatal(err)
		}
		if c.GetError() != "" {
			t.Fatal(c.GetError())
		}
		copy(got[c.GetOffset():], c.GetData())
		if c.GetComplete() {
			break
		}
		chunks++
	}
	if chunks < 2 || !bytes.Equal(got, want) {
		t.Fatalf("chunks=%d intact=%v", chunks, bytes.Equal(got, want))
	}
}
