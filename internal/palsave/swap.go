package palsave

import (
	"bytes"
	"errors"
	"fmt"
)

// swapMarker is a stand-in used while two IDs trade places. It must not occur in the document.
var swapMarker = Guid{'W', 'A', 'R', 'D', 'E', 'N', '-', 'S', 'W', 'A', 'P', '-', 'T', 'M', 'P', '!'}

// SwapIDs trades two player IDs everywhere they occur in a GVAS document, and returns the new
// document. The two 16-byte values have the same length, so nothing in the file moves: the
// swap changes whose character is whose and leaves the structure alone.
//
// It is a two-way swap on purpose: whatever the file recorded for the second ID (a stub made
// by a failed join, or a real character) moves to the first ID instead of colliding with the
// character that arrives. The counts are of how often each ID occurred before.
func SwapIDs(gvas []byte, a, b Guid) (out []byte, countA, countB int, err error) {
	switch {
	case a == b:
		return nil, 0, 0, errors.New("those are the same player ID")
	case a.IsZero() || b.IsZero():
		return nil, 0, 0, errors.New("a player ID can't be empty")
	case len(gvas) < 4 || string(gvas[:4]) != "GVAS":
		return nil, 0, 0, errors.New("not a save document")
	}
	if bytes.Contains(gvas, swapMarker[:]) {
		return nil, 0, 0, errors.New("the file holds Warden's swap marker already; nothing was changed")
	}
	countA, countB = bytes.Count(gvas, a[:]), bytes.Count(gvas, b[:])
	out = bytes.ReplaceAll(gvas, a[:], swapMarker[:])
	out = bytes.ReplaceAll(out, b[:], a[:])
	out = bytes.ReplaceAll(out, swapMarker[:], b[:])
	if len(out) != len(gvas) {
		return nil, 0, 0, errors.New("the swap changed the file's size, so it was thrown away")
	}
	if na, nb := bytes.Count(out, a[:]), bytes.Count(out, b[:]); na != countB || nb != countA {
		return nil, 0, 0, fmt.Errorf("the swap's own check failed (%d/%d became %d/%d), so it was thrown away", countA, countB, na, nb)
	}
	return out, countA, countB, nil
}
