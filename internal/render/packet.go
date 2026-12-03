package render

import (
	"encoding/binary"
	"fmt"
)

const (
	ChunkSize      = 256
	MaxPacketCount = 1_024
	CommandAnim    = 0x8b
)

// ProtocolFrame wraps a command byte and payload body in the Divoom MiniToo 0x01..0x02 envelope
// with a 16-bit little-endian length and 16-bit additive checksum.
func ProtocolFrame(command byte, body []byte) ([]byte, error) {
	if len(body) > 65_000 {
		return nil, fmt.Errorf("protocol body too large: %d", len(body))
	}
	frame := make([]byte, 7+len(body))
	frame[0] = 0x01
	binary.LittleEndian.PutUint16(frame[1:3], uint16(len(body)+3))
	frame[3] = command
	copy(frame[4:], body)

	var checksum uint16
	for _, b := range frame[1 : len(frame)-3] {
		checksum += uint16(b)
	}
	binary.LittleEndian.PutUint16(frame[len(frame)-3:len(frame)-1], checksum)
	frame[len(frame)-1] = 0x02
	return frame, nil
}

// BuildPacketFile encodes a zstd-compressed animation payload into the length-prefixed
// sequence of 0x8b RFCOMM packets consumed by minitoo-transport.
func BuildPacketFile(compressed []byte, frameCount, speedMs int) ([]byte, error) {
	if len(compressed) == 0 || len(compressed) > MaxCompressedBytes {
		return nil, fmt.Errorf("compressed payload empty or too large: %d", len(compressed))
	}
	if frameCount < 1 || frameCount > 32 {
		return nil, fmt.Errorf("frameCount must be 1..32, got %d", frameCount)
	}
	if speedMs < 40 || speedMs > 5000 {
		return nil, fmt.Errorf("speedMs must be 40..5000, got %d", speedMs)
	}

	payload := make([]byte, 10+len(compressed))
	payload[0] = 0x25
	payload[1] = byte(frameCount)
	binary.BigEndian.PutUint16(payload[2:4], uint16(speedMs))
	payload[4] = 0x08
	payload[5] = 0x08
	binary.BigEndian.PutUint32(payload[6:10], uint32(len(compressed)))
	copy(payload[10:], compressed)

	var total [4]byte
	binary.LittleEndian.PutUint32(total[:], uint32(len(payload)))

	packets := make([][]byte, 0, 1+(len(payload)+ChunkSize-1)/ChunkSize)

	initBody := make([]byte, 5)
	initBody[0] = 0x00
	copy(initBody[1:5], total[:])
	initFrame, err := ProtocolFrame(CommandAnim, initBody)
	if err != nil {
		return nil, err
	}
	packets = append(packets, initFrame)

	for offset, seq := 0, uint16(0); offset < len(payload); offset, seq = offset+ChunkSize, seq+1 {
		end := offset + ChunkSize
		if end > len(payload) {
			end = len(payload)
		}
		chunk := payload[offset:end]
		body := make([]byte, 7+len(chunk))
		body[0] = 0x01
		copy(body[1:5], total[:])
		binary.LittleEndian.PutUint16(body[5:7], seq)
		copy(body[7:], chunk)

		pkt, err := ProtocolFrame(CommandAnim, body)
		if err != nil {
			return nil, err
		}
		packets = append(packets, pkt)
	}

	if len(packets) > MaxPacketCount {
		return nil, fmt.Errorf("encoded animation exceeds %d packets (%d)", MaxPacketCount, len(packets))
	}

	outSize := 0
	for _, p := range packets {
		outSize += 2 + len(p)
	}
	out := make([]byte, 0, outSize)
	var lenBuf [2]byte
	for _, p := range packets {
		binary.LittleEndian.PutUint16(lenBuf[:], uint16(len(p)))
		out = append(out, lenBuf[:]...)
		out = append(out, p...)
	}
	return out, nil
}
