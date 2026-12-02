package c1device

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

type mockIMEConn struct {
	handler func(reqBytes []byte) ([]byte, error)
	closed  bool
	reply   []byte
	err     error
}

func (m *mockIMEConn) WritePacket(pkt []byte, _ time.Duration) error {
	if m.closed {
		return ErrIMEClosed
	}
	m.reply, m.err = m.handler(pkt)
	return nil
}

func (m *mockIMEConn) ReadPacket(buf []byte, _ time.Duration) (int, error) {
	if m.closed {
		return 0, ErrIMEClosed
	}
	if m.err != nil {
		return 0, m.err
	}
	return copy(buf, m.reply), nil
}

func (m *mockIMEConn) Close() error {
	m.closed = true
	return nil
}

func buildMockReply(reqBytes []byte, flags, status uint32, preedit, commit string, candidates []string) []byte {
	op := binary.BigEndian.Uint16(reqBytes[6:8])
	seq := binary.BigEndian.Uint32(reqBytes[8:12])
	keysym := binary.BigEndian.Uint32(reqBytes[16:20])

	var out []byte
	hdr := make([]byte, imeWireReplyHeader)
	binary.BigEndian.PutUint32(hdr[0:4], imeWireMagic)
	binary.BigEndian.PutUint16(hdr[4:6], IMEProtocolVersion)
	binary.BigEndian.PutUint16(hdr[6:8], op|imeWireReplyBit)
	binary.BigEndian.PutUint32(hdr[8:12], seq)
	binary.BigEndian.PutUint32(hdr[16:20], keysym)
	binary.BigEndian.PutUint32(hdr[20:24], flags)
	binary.BigEndian.PutUint32(hdr[24:28], status)
	binary.BigEndian.PutUint16(hdr[32:34], uint16(len(preedit)))
	binary.BigEndian.PutUint16(hdr[34:36], uint16(len(commit)))
	binary.BigEndian.PutUint16(hdr[36:38], uint16(len(candidates)))

	out = append(out, hdr...)
	out = append(out, preedit...)
	out = append(out, commit...)
	for _, cand := range candidates {
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(cand)))
		out = append(out, l[:]...)
		out = append(out, cand...)
	}
	binary.BigEndian.PutUint32(out[12:16], uint32(len(out)))
	return out
}

func TestIMEWireRoundTrip(t *testing.T) {
	req := IMERequest{Operation: IMEOpKey, Keysym: 'n', Modifiers: 0}
	pkt, err := encodeIMERequest(req, 7)
	if err != nil {
		t.Fatalf("encodeIMERequest: %v", err)
	}
	if binary.BigEndian.Uint32(pkt[0:4]) != imeWireMagic ||
		binary.BigEndian.Uint16(pkt[4:6]) != 1 ||
		binary.BigEndian.Uint16(pkt[6:8]) != uint16(IMEOpKey) ||
		binary.BigEndian.Uint32(pkt[8:12]) != 7 ||
		binary.BigEndian.Uint32(pkt[12:16]) != 32 ||
		binary.BigEndian.Uint32(pkt[16:20]) != 'n' {
		t.Fatalf("unexpected request wire bytes: %x", pkt)
	}

	raw := buildMockReply(pkt[:], IMEFlagReady|IMEFlagChinese|IMEFlagComposing|IMEFlagConsumed,
		IMEStatusOK, "ni", "", []string{"你", "泥", "拟"})
	resp, err := decodeIMEResponse(raw, req, 7)
	if err != nil {
		t.Fatalf("decodeIMEResponse: %v", err)
	}
	if !resp.Ready() || !resp.Chinese() || !resp.Composing() || !resp.Consumed() {
		t.Fatalf("unexpected flags: %#x", resp.Flags)
	}
	if resp.Preedit != "ni" || resp.Commit != "" || len(resp.Candidates) != 3 || resp.Candidates[0] != "你" {
		t.Fatalf("unexpected decoded response: %+v", resp)
	}

	// Sequence mismatch must be rejected.
	if _, err := decodeIMEResponse(raw, req, 8); !errors.Is(err, ErrIMEProtocol) {
		t.Fatalf("expected ErrIMEProtocol on seq mismatch, got %v", err)
	}
	// Invalid UTF-8 candidate must be rejected.
	bad := buildMockReply(pkt[:], IMEFlagReady, IMEStatusOK, "ni", "", []string{"\xff"})
	if _, err := decodeIMEResponse(bad, req, 7); !errors.Is(err, ErrIMEProtocol) {
		t.Fatalf("expected ErrIMEProtocol on invalid utf8, got %v", err)
	}
	// Embedded NUL byte must be rejected.
	nul := buildMockReply(pkt[:], IMEFlagReady, IMEStatusOK, "a\x00b", "", nil)
	if _, err := decodeIMEResponse(nul, req, 7); !errors.Is(err, ErrIMEProtocol) {
		t.Fatalf("expected ErrIMEProtocol on NUL byte, got %v", err)
	}
}

func TestIMEClientOperationsAndFailClosed(t *testing.T) {
	var seenOps []uint16
	conn := &mockIMEConn{
		handler: func(reqBytes []byte) ([]byte, error) {
			op := binary.BigEndian.Uint16(reqBytes[6:8])
			seenOps = append(seenOps, op)
			switch uint32(op) {
			case IMEOpStatus:
				return buildMockReply(reqBytes, IMEFlagReady, IMEStatusOK, "", "", nil), nil
			case IMEOpMode:
				val := binary.BigEndian.Uint32(reqBytes[24:28])
				flags := IMEFlagReady | IMEFlagConsumed
				if val == IMEModeChinese {
					flags |= IMEFlagChinese
				}
				return buildMockReply(reqBytes, flags, IMEStatusOK, "", "", nil), nil
			case IMEOpKey:
				return buildMockReply(reqBytes, IMEFlagReady|IMEFlagChinese|IMEFlagComposing|IMEFlagConsumed,
					IMEStatusOK, "nihao", "", []string{"你好", "拟好"}), nil
			case IMEOpSelect:
				return buildMockReply(reqBytes, IMEFlagReady|IMEFlagChinese|IMEFlagConsumed,
					IMEStatusOK, "", "你好", nil), nil
			case IMEOpPage:
				return buildMockReply(reqBytes, IMEFlagReady|IMEFlagChinese|IMEFlagComposing|IMEFlagConsumed,
					IMEStatusOK, "n", "", []string{"你"}), nil
			case IMEOpCancel:
				return buildMockReply(reqBytes, IMEFlagReady|IMEFlagChinese|IMEFlagConsumed,
					IMEStatusOK, "", "", nil), nil
			case IMEOpPurpose:
				return buildMockReply(reqBytes, IMEFlagReady|IMEFlagPassword|IMEFlagConsumed,
					IMEStatusOK, "", "", nil), nil
			default:
				return nil, ErrIMEProtocol
			}
		},
	}

	client := newIMEClient(conn, time.Second)
	if resp, err := client.Status(); err != nil || !resp.Ready() {
		t.Fatalf("Status failed: %+v %v", resp, err)
	}
	if resp, err := client.SetChinese(true); err != nil || !resp.Chinese() {
		t.Fatalf("SetChinese failed: %+v %v", resp, err)
	}
	if resp, mapped, err := client.SendEvent(Event{Key: KeyRune, Rune: 'n'}); err != nil || !mapped || resp.Preedit != "nihao" {
		t.Fatalf("SendEvent failed: %+v mapped=%v err=%v", resp, mapped, err)
	}
	if _, mapped, err := client.SendEvent(Event{Key: KeyPause}); err != nil || mapped {
		t.Fatalf("unmapped key should not send: mapped=%v err=%v", mapped, err)
	}
	if resp, err := client.Select(0); err != nil || resp.Commit != "你好" {
		t.Fatalf("Select failed: %+v %v", resp, err)
	}
	if _, err := client.Select(5); !errors.Is(err, ErrIMEProtocol) {
		t.Fatalf("out-of-range Select must fail: %v", err)
	}
	if _, err := client.PageNext(); err != nil {
		t.Fatalf("PageNext failed: %v", err)
	}
	if _, err := client.PagePrev(); err != nil {
		t.Fatalf("PagePrev failed: %v", err)
	}
	if _, err := client.Cancel(); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if resp, err := client.SetPassword(true); err != nil || !resp.Password() {
		t.Fatalf("SetPassword failed: %+v %v", resp, err)
	}

	// Transport failure must fail closed and close the underlying connection.
	conn.handler = func(reqBytes []byte) ([]byte, error) {
		return nil, ErrIMETimeout
	}
	if _, err := client.SendKey('a', 0); !errors.Is(err, ErrIMETimeout) {
		t.Fatalf("expected timeout, got %v", err)
	}
	if !conn.closed {
		t.Fatalf("transport error must close connection fail-closed")
	}
	if _, err := client.Status(); !errors.Is(err, ErrIMEClosed) {
		t.Fatalf("expected ErrIMEClosed after fail-closed, got %v", err)
	}
}
