package githttp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// pkt-line format: 4-byte hex length prefix + payload. "0000" is flush packet.

// PktLine encodes a string as a pkt-line frame.
func PktLine(data string) []byte {
	l := len(data) + 4
	return []byte(fmt.Sprintf("%04x%s", l, data))
}

// PktLineBytes encodes a byte slice as a pkt-line frame.
func PktLineBytes(payload []byte) []byte {
	l := len(payload) + 4
	header := []byte(fmt.Sprintf("%04x", l))
	out := make([]byte, 0, len(header)+len(payload))
	out = append(out, header...)
	out = append(out, payload...)
	return out
}

// PktFlush returns the pkt-line flush packet ("0000").
func PktFlush() []byte {
	return []byte("0000")
}

const (
	// MaxPktLinePayload is the maximum pkt-line payload in bytes (length includes 4-byte hex prefix).
	MaxPktLinePayload = 65516
	// SidebandMaxChunk is the maximum data chunk for a sideband packet (one byte is the channel id).
	SidebandMaxChunk = MaxPktLinePayload - 1
)

// SidebandPacket wraps payload in a sideband pkt-line frame on the given channel.
func SidebandPacket(channel byte, payload []byte) []byte {
	frame := make([]byte, 1+len(payload))
	frame[0] = channel
	copy(frame[1:], payload)
	return PktLineBytes(frame)
}

// WriteSideband writes payload to w as one or more sideband pkt-line packets on channel.
func WriteSideband(w io.Writer, channel byte, payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	for len(payload) > 0 {
		chunkSize := SidebandMaxChunk
		if len(payload) < chunkSize {
			chunkSize = len(payload)
		}
		chunk := payload[:chunkSize]
		if _, err := w.Write(SidebandPacket(channel, chunk)); err != nil {
			return err
		}
		payload = payload[chunkSize:]
	}
	return nil
}

// SplitPktPayloadAndCapabilities parses a pkt-line payload that may carry a
// NUL-separated capability string (receive-pack) or space-separated capabilities
// on the first "want" line (upload-pack).
func SplitPktPayloadAndCapabilities(line string) (string, map[string]bool) {
	payload := line
	caps := map[string]bool{}
	if idx := strings.IndexByte(line, 0); idx >= 0 {
		payload = line[:idx]
		rawCaps := line[idx+1:]
		for _, capName := range bytes.Fields([]byte(rawCaps)) {
			if len(capName) == 0 {
				continue
			}
			caps[string(capName)] = true
		}
		return payload, caps
	}

	// upload-pack "want" lines carry capabilities as space-separated tokens
	// after the object id on the first line.
	fields := strings.Fields(line)
	if len(fields) >= 3 && fields[0] == "want" {
		payload = strings.Join(fields[:2], " ")
		for _, capName := range fields[2:] {
			caps[capName] = true
		}
	}
	return payload, caps
}

// ReadPktLine reads one pkt-line frame from r. Returns nil for a flush packet.
func ReadPktLine(r *bufio.Reader) ([]byte, error) {
	hexLen := make([]byte, 4)
	if _, err := io.ReadFull(r, hexLen); err != nil {
		return nil, err
	}
	l, err := strconv.ParseInt(string(hexLen), 16, 32)
	if err != nil {
		return nil, fmt.Errorf("invalid pkt-line length: %s", hexLen)
	}
	if l == 0 {
		return nil, nil // flush packet
	}
	if l < 4 {
		return nil, fmt.Errorf("invalid pkt-line length: %d", l)
	}
	payload := make([]byte, l-4)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}
