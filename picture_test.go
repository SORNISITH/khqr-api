package khqrapi

import (
	"bytes"
	"testing"
)

func TestPicture(t *testing.T) {
	png, id, owner, err := Picture("ann_shop@aclb", "ANN SHOP", "")
	if err != nil || id != "ann_shop@aclb" || owner != "ANN SHOP" {
		t.Fatal(id, owner, err)
	}
	text, name, err := Read(bytes.NewReader(png))
	if err != nil || name != "ANN SHOP" {
		t.Fatal(name, err)
	}
	// The text of a KHQR stays as it is.
	if png, id, _, err = Picture(text, "", ""); err != nil || id != "ann_shop@aclb" {
		t.Fatal(id, err)
	}
	if again, _, err := Read(bytes.NewReader(png)); err != nil || again != text {
		t.Error(again, err)
	}
	if _, _, _, err := Picture("nobody", "ANN", ""); err == nil {
		t.Error("a wrong account has a picture")
	}
}
