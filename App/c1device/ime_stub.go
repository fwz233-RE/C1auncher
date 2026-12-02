//go:build !linux

package c1device

func imeSocketPresent(string) bool {
	return false
}

func openIMEConn(string) (imeConn, error) {
	return nil, ErrIMEUnavailable
}
