//go:build !router

package wglink

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"nmb/internal/testbed/host"

	nmbclock "nmb/internal/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

// serve answers each request line with the reply of its verb and records the lines.
func serve(t *testing.T, replies map[string]string) (string, <-chan string) {
	path := filepath.Join(t.TempDir(), "ctl.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			got <- answer(c, replies)
		}
	}()
	return path, got
}

// answer reads one line, writes the reply of its verb and closes.
func answer(c net.Conn, replies map[string]string) string {
	defer func() { _ = c.Close() }()
	line, _ := bufio.NewReader(c).ReadString('\n')
	for verb, rep := range replies {
		if strings.Contains(line, `"verb":"`+verb+`"`) {
			_, _ = c.Write([]byte(rep + "\n"))
		}
	}
	return line
}

func TestLink(t *testing.T) {
	path, got := serve(t, map[string]string{
		"status":      `{"ok":true,"status":{"supported":true,"state":"running","port":51820,"peers_total":3,"peers_online":2,"forwarding":{"forwarding":true}}}`,
		"peer.add":    `{"ok":true,"issued":{"profile":"[Interface]\nPrivateKey = secret","qr_png":"iVBORw==","applied":true}}`,
		"peer.delete": `{"ok":false,"code":"not_found"}`,
	})
	wall := nmbclock.New(nil, nil).Wall
	l := Link{Path: path, Now: wall}
	ctx := context.Background()
	st, err := l.Status(ctx)
	if fmt.Sprintf("%+v %v", st, err) != "{Supported:true State:running Port:51820 Total:3 Online:2 Forwarding:true} <nil>" {
		t.Fatalf("%+v %v", st, err)
	}
	png, applied, code, err := l.Add(ctx, "phone")
	if fmt.Sprintf("%q %v %q %v", png, applied, code, err) != `"\x89PNG" true "" <nil>` {
		t.Fatalf("%q %v %q %v", png, applied, code, err)
	}
	if code, err := l.Delete(ctx, "phone"); fmt.Sprintf("%s %v", code, err) != "not_found <nil>" {
		t.Fatal(code, err)
	}
	<-got
	if add := <-got; !strings.Contains(add, `"name":"phone"`) || strings.Contains(add, "endpoint") {
		t.Fatalf("%q", add)
	}
	if _, err := (Link{Path: path + "x", Now: wall}).Status(ctx); err == nil {
		t.Fatal("no socket, no error")
	}
}
