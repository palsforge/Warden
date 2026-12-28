package palsave

import (
	"bytes"
	"testing"
)

func TestSwapIDs(t *testing.T) {
	a, b := Guid{1, 2, 3, 4}, Guid{9, 8, 7, 6}
	doc := append([]byte("GVAS...."), a[:]...)
	doc = append(doc, []byte("mid")...)
	doc = append(doc, b[:]...)
	doc = append(doc, a[:]...)
	out, na, nb, err := SwapIDs(doc, a, b)
	if err != nil || na != 2 || nb != 1 || len(out) != len(doc) {
		t.Fatalf("%v %d %d", err, na, nb)
	}
	if bytes.Count(out, a[:]) != 1 || bytes.Count(out, b[:]) != 2 {
		t.Fatal("not swapped")
	}
	back, _, _, err := SwapIDs(out, a, b)
	if err != nil || !bytes.Equal(back, doc) {
		t.Fatal("swapping twice isn't the identity")
	}
	if _, _, _, err := SwapIDs(doc, a, a); err == nil {
		t.Fatal("same ID accepted")
	}
	if _, _, _, err := SwapIDs(doc, a, Guid{}); err == nil {
		t.Fatal("empty ID accepted")
	}
	if _, _, _, err := SwapIDs([]byte("nope"), a, b); err == nil {
		t.Fatal("non-GVAS accepted")
	}
	// absent ID: nothing to swap is reported through the counts
	if _, na, _, err := SwapIDs(doc, Guid{5, 5, 5, 5}, b); err != nil || na != 0 {
		t.Fatalf("absent ID: %v %d", err, na)
	}
	marked := append(append([]byte{}, doc...), swapMarker[:]...)
	if _, _, _, err := SwapIDs(marked, a, b); err == nil {
		t.Fatal("document with the marker accepted")
	}
}
