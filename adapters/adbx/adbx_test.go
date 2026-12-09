package adbx

import (
	"context"
	"testing"

	"github.com/piyasak/androidservice/adapters/execx"
)

func TestEncodeText(t *testing.T) {
	if s, err := EncodeText("demo user@x.com"); err != nil || s != "demo%suser@x.com" {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"a;b", "$(id)", "a`b`", "a|b", "a&b", "a\"b", "a'b", "a>b", "a\\b"} {
		if _, err := EncodeText(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestConnectRefusesNonLoopback(t *testing.T) {
	r := &execx.Runner{Paths: map[string]string{"adb": "/bin/true"}}
	for _, ep := range []string{"0.0.0.0:5555", "10.0.0.5:5555", "example.com:5555"} {
		if err := Connect(context.Background(), r, ep); err == nil {
			t.Errorf("%s must be refused", ep)
		}
	}
}

func TestParseHierarchy(t *testing.T) {
	x := `junk<?xml version='1.0'?><hierarchy><node text="Pay now" resource-id="a:id/pay" clickable="true" password="false" bounds="[0,10][100,60]"><node text="" password="true" bounds="[1,2][3,4]"/></node></hierarchy>trailer`
	n, err := ParseHierarchy([]byte(x))
	if err != nil {
		t.Fatal(err)
	}
	f := n.Flatten()
	if len(f) != 3 || f[1].Text != "Pay now" || f[1].Bounds != [4]int{0, 10, 100, 60} || !f[2].Password {
		t.Fatalf("%+v", f)
	}
}
