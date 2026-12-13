package rcon

import (
	"context"
	"errors"
	"net"
	"testing"
)

// fakeServer answers like Palworld: an empty value, then the auth answer, then the command's reply.
func fakeServer(t *testing.T, password string, reply func(cmd string) string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				id, _, body, err := read(c)
				if err != nil {
					return
				}
				write(c, id, 0, "")
				if body != password {
					write(c, -1, typeAuthResponse, "")
					return
				}
				write(c, id, typeAuthResponse, "")
				id, _, cmd, err := read(c)
				if err != nil {
					return
				}
				write(c, id, 0, reply(cmd))
			}(c)
		}
	}()
	return l.Addr().String()
}

func TestExec(t *testing.T) {
	addr := fakeServer(t, "secret", func(cmd string) string { return "ran: " + cmd })
	got, err := Exec(context.Background(), addr, "secret", "summon Warden_test")
	if err != nil || got != "ran: summon Warden_test" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := Exec(context.Background(), addr, "wrong", "info"); !errors.Is(err, ErrAuth) {
		t.Fatalf("wrong password: %v", err)
	}
}
