package tunnel

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// upgradeOnce sends one hand-made upgrade request and returns the status
// code and, on 101, the open connection.
func upgradeOnce(t *testing.T, addr, slot, signer, auth string, ts int64) (int, net.Conn) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: relay\r\nConnection: Upgrade\r\nUpgrade: %s\r\n%s: %s\r\n%s: %s\r\n%s: %d\r\n%s: %s\r\n\r\n",
		TunnelEndpoint, UpgradeProtocol, HeaderSlotID, slot, HeaderSignerID, signer, HeaderTimestamp, ts, HeaderAuth, auth); err != nil {
		t.Fatalf("write: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return resp.StatusCode, nil
	}
	_ = conn.SetDeadline(time.Time{})
	return resp.StatusCode, conn
}

// A captured upgrade header must not open a second session, and must not
// push the real one out.
func TestHandleUpgrade_RefusesReplayedHeader(t *testing.T) {
	key := mustKey(t)
	var reg Registry
	srv := httptest.NewServer(HandleUpgrade(&reg, AuthMap{"slot": {Key: key}}, nil))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	sign := func(ts int64) string {
		auth, err := SignAuth(key, AuthInputs{Version: UpgradeProtocol, SlotID: "slot", SignerID: "home", Timestamp: ts})
		if err != nil {
			t.Fatalf("SignAuth: %v", err)
		}
		return auth
	}
	ts := time.Now().Unix()
	auth := sign(ts)
	code, conn := upgradeOnce(t, addr, "slot", "home", auth, ts)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("first use: status %d, want 101", code)
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	first, ok := reg.Lookup("slot")
	for ; !ok && time.Now().Before(deadline); first, ok = reg.Lookup("slot") {
		time.Sleep(5 * time.Millisecond)
	}
	if !ok {
		t.Fatal("the first session was not registered")
	}

	for name, replay := range map[string]string{"same bytes": auth, "upper case": strings.ToUpper(auth)} {
		if code, _ := upgradeOnce(t, addr, "slot", "home", replay, ts); code != http.StatusUnauthorized {
			t.Errorf("replay (%s): status %d, want 401", name, code)
		}
	}
	if cur, ok := reg.Lookup("slot"); !ok || cur != first || cur.IsClosed() {
		t.Error("the replay disturbed the live session")
	}

	// A fresh header from the key holder still replaces the old session.
	code, conn2 := upgradeOnce(t, addr, "slot", "home", sign(ts-1), ts-1)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("fresh header: status %d, want 101", code)
	}
	_ = conn2.Close()
}

func TestRegistry_UseAuthOnceForgetsOnlyExpiredHeaders(t *testing.T) {
	var reg Registry
	base := time.Unix(1_800_000_000, 0)
	at := func(sec int64) func() time.Time {
		return func() time.Time { return base.Add(time.Duration(sec) * time.Second) }
	}
	mac := func(s string) [sha256.Size]byte { return sha256.Sum256([]byte(s)) }
	ts := base.Unix()

	if err := reg.useAuthOnce(mac("now"), ts, at(0)); err != nil {
		t.Fatalf("first use: %v", err)
	}
	// Dated 60 s ahead: valid until 120 s from now.
	if err := reg.useAuthOnce(mac("ahead"), ts+60, at(0)); err != nil {
		t.Fatalf("first use of a header from a fast clock: %v", err)
	}
	for _, sec := range []int64{0, 30, 60} {
		if err := reg.useAuthOnce(mac("now"), ts, at(sec)); !errors.Is(err, errAuthReused) {
			t.Errorf("after %d s: %v, want errAuthReused", sec, err)
		}
	}
	if err := reg.useAuthOnce(mac("now"), ts, at(61)); err == nil || errors.Is(err, errAuthReused) {
		t.Errorf("after 61 s: %v, want a timestamp error", err)
	}
	if err := reg.useAuthOnce(mac("later"), ts+61, at(61)); err != nil {
		t.Fatalf("another header: %v", err)
	}
	if _, kept := reg.usedAuth[mac("now")]; kept {
		t.Error("an expired header is still held")
	}
	if err := reg.useAuthOnce(mac("ahead"), ts+60, at(120)); !errors.Is(err, errAuthReused) {
		t.Errorf("the header from a fast clock after 120 s: %v, want errAuthReused", err)
	}
	if err := reg.useAuthOnce(mac("last"), ts+121, at(121)); err != nil {
		t.Fatalf("last header: %v", err)
	}
	if n := len(reg.usedAuth); n != 2 {
		t.Errorf("%d headers held after both expired, want 2 (later, last)", n)
	}
}
