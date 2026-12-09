package artifacts

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestFSStore(t *testing.T) {
	f := &FS{Dir: t.TempDir()}
	k := Key("11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222")
	n, sha, err := f.Put(k, strings.NewReader("hello"), 10)
	if err != nil || n != 5 || sha != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatal(n, sha, err)
	}
	r, err := f.Open(k)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "hello" {
		t.Fatal(string(b))
	}
	if _, _, err := f.Put(k, strings.NewReader("too long payload"), 4); !errors.Is(err, ErrTooLarge) {
		t.Fatal("size limit not enforced")
	}
	if _, err := f.Open("../../etc/passwd"); err == nil {
		t.Fatal("path traversal accepted")
	}
	if err := f.Delete(k); err != nil {
		t.Fatal(err)
	}
}
