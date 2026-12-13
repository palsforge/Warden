// Package rcon is a small Source RCON client. Warden uses it for the few PalDefender commands
// that have no REST endpoint, such as "summon <PalSummon file>" for custom summons. Palworld's own
// RCON is deprecated for everything else (Warden uses the REST API for those).
package rcon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	typeAuth         = 3
	typeAuthResponse = 2 // the same number as typeExec; the direction tells them apart
	typeExec         = 2
	maxBody          = 1 << 20
)

// ErrAuth means the server refused the password. Palworld itself never does: it accepts any
// password at sign-in and then answers every command with an empty reply, so callers should
// treat an empty reply to a command that always answers as a failure.
var ErrAuth = errors.New("rcon: the server refused the admin password")

// Exec connects to addr (host:port), signs in with password, runs one command and returns
// the server's reply. Each call uses its own connection: Warden runs a handful of commands
// an hour, and Palworld drops idle RCON connections.
func Exec(ctx context.Context, addr, password, command string) (string, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("rcon: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	if err := write(conn, 1, typeAuth, password); err != nil {
		return "", err
	}
	for i := 0; ; i++ { // some servers send an empty response value before the auth answer
		id, typ, _, err := read(conn)
		if err != nil {
			return "", err
		}
		if id == -1 {
			return "", ErrAuth
		}
		if typ == typeAuthResponse {
			break
		}
		if i > 2 {
			return "", errors.New("rcon: no answer to the sign-in")
		}
	}
	if err := write(conn, 2, typeExec, command); err != nil {
		return "", err
	}
	_, _, body, err := read(conn)
	if err != nil {
		return "", err
	}
	return body, nil
}

func write(w io.Writer, id, typ int32, body string) error {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, int32(4+4+len(body)+2))
	binary.Write(&b, binary.LittleEndian, id)
	binary.Write(&b, binary.LittleEndian, typ)
	b.WriteString(body)
	b.Write([]byte{0, 0})
	if _, err := w.Write(b.Bytes()); err != nil {
		return fmt.Errorf("rcon: %w", err)
	}
	return nil
}

func read(r io.Reader) (id, typ int32, body string, err error) {
	var size int32
	if err = binary.Read(r, binary.LittleEndian, &size); err != nil {
		return 0, 0, "", fmt.Errorf("rcon: no reply: %w", err)
	}
	if size < 10 || size > maxBody {
		return 0, 0, "", fmt.Errorf("rcon: bad packet size %d", size)
	}
	buf := make([]byte, size)
	if _, err = io.ReadFull(r, buf); err != nil {
		return 0, 0, "", fmt.Errorf("rcon: %w", err)
	}
	id = int32(binary.LittleEndian.Uint32(buf[0:4]))
	typ = int32(binary.LittleEndian.Uint32(buf[4:8]))
	body = string(bytes.TrimRight(buf[8:], "\x00"))
	return id, typ, body, nil
}
