package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
)

// RDP protocol constants
const (
	ProtocolSSL      = 0x00000001
	ProtocolHYBRID   = 0x00000002
	ProtocolRDSTLS   = 0x00000004
	ProtocolHYBRIDEX = 0x00000008
)

// recvExact reads exactly n bytes from conn.
func recvExact(conn net.Conn, n int) ([]byte, error) {
	buf := make([]byte, n)
	_, err := io.ReadFull(conn, buf)
	if err != nil {
		return nil, err
	}
	return buf, nil
}

// recvTPKT reads a TPKT packet: 4-byte header then body.
func recvTPKT(conn net.Conn) ([]byte, error) {
	header, err := recvExact(conn, 4)
	if err != nil {
		return nil, err
	}
	if header[0] != 0x03 {
		return nil, fmt.Errorf("not a TPKT packet, header=%x", header)
	}
	length := binary.BigEndian.Uint16(header[2:4])
	if length < 4 {
		return nil, fmt.Errorf("invalid TPKT length=%d", length)
	}
	body, err := recvExact(conn, int(length-4))
	if err != nil {
		return nil, err
	}
	return append(header, body...), nil
}

// getX224SourceRef extracts src_ref from X.224 Connection Request.
func getX224SourceRef(x224 []byte) []byte {
	if len(x224) >= 11 && x224[5] == 0xE0 {
		return x224[8:10]
	}
	return []byte{0x00, 0x00}
}

// parseRequestedProtocols extracts requestedProtocols from RDP Negotiation Request.
func parseRequestedProtocols(x224 []byte) uint32 {
	for i := 0; i+8 <= len(x224); i++ {
		if x224[i] == 0x01 && x224[i+1] == 0x00 && x224[i+2] == 0x08 && x224[i+3] == 0x00 {
			return binary.LittleEndian.Uint32(x224[i+4 : i+8])
		}
	}
	return 0
}

func chooseProtocol(requested uint32, force *int) uint32 {
	if force != nil {
		return uint32(*force)
	}
	if requested&ProtocolHYBRIDEX != 0 {
		return ProtocolHYBRIDEX
	}
	if requested&ProtocolHYBRID != 0 {
		return ProtocolHYBRID
	}
	if requested&ProtocolSSL != 0 {
		return ProtocolSSL
	}
	return ProtocolHYBRIDEX
}

// buildRdpNegResponse builds X.224 Connection Confirm + RDP Negotiation Response.
func buildRdpNegResponse(clientReq []byte, flags int, forceProto *int) []byte {
	dstRef := getX224SourceRef(clientReq)
	requested := parseRequestedProtocols(clientReq)
	selected := chooseProtocol(requested, forceProto)

	x224CC := make([]byte, 0, 7)
	x224CC = append(x224CC, 0x0e)   // LI
	x224CC = append(x224CC, 0xd0)   // Type
	x224CC = append(x224CC, dstRef...)
	x224CC = append(x224CC, 0x12, 0x34, 0x00)

	negRsp := make([]byte, 8)
	negRsp[0] = 0x02
	negRsp[1] = byte(flags)
	negRsp[2] = 0x08
	negRsp[3] = 0x00
	binary.LittleEndian.PutUint32(negRsp[4:8], selected)

	payload := append(x224CC, negRsp...)
	tpkt := make([]byte, 4)
	tpkt[0] = 0x03
	tpkt[1] = 0x00
	binary.BigEndian.PutUint16(tpkt[2:4], uint16(len(payload)+4))
	return append(tpkt, payload...)
}

// recvTLSRecord reads the first TLS record (should be ClientHello).
func recvTLSRecord(conn net.Conn) ([]byte, error) {
	header, err := recvExact(conn, 5)
	if err != nil {
		return nil, err
	}
	if header[0] != 0x16 {
		return nil, fmt.Errorf("not TLS handshake record, header=%x", header)
	}
	length := binary.BigEndian.Uint16(header[3:5])
	body, err := recvExact(conn, int(length))
	if err != nil {
		return nil, err
	}
	return append(header, body...), nil
}

// parseSNIFromClientHello extracts the first hostname from SNI extension.
func parseSNIFromClientHello(record []byte) string {
	if len(record) < 5 || record[0] != 0x16 {
		return ""
	}
	p := 5
	if p >= len(record) || record[p] != 0x01 {
		return ""
	}
	p++
	if p+3 > len(record) {
		return ""
	}
	hsLen := int(record[p])<<16 | int(record[p+1])<<8 | int(record[p+2])
	p += 3
	hsEnd := p + hsLen
	if hsEnd > len(record) {
		return ""
	}
	p += 2 + 32 // version + random
	if p >= hsEnd {
		return ""
	}
	sidLen := int(record[p])
	p += 1 + sidLen
	if p+2 > hsEnd {
		return ""
	}
	csLen := binary.BigEndian.Uint16(record[p : p+2])
	p += 2 + int(csLen)
	if p >= hsEnd {
		return ""
	}
	compLen := int(record[p])
	p += 1 + compLen
	if p+2 > hsEnd {
		return ""
	}
	extTotalLen := binary.BigEndian.Uint16(record[p : p+2])
	p += 2
	extEnd := p + int(extTotalLen)
	if extEnd > hsEnd {
		extEnd = hsEnd
	}
	for p+4 <= extEnd {
		extType := binary.BigEndian.Uint16(record[p : p+2])
		extLen := binary.BigEndian.Uint16(record[p+2 : p+4])
		p += 4
		extData := record[p : p+int(extLen)]
		p += int(extLen)
		if extType == 0x0000 {
			if len(extData) < 2 {
				return ""
			}
			nameListLen := binary.BigEndian.Uint16(extData[0:2])
			q := 2
			nameListEnd := q + int(nameListLen)
			if nameListEnd > len(extData) {
				nameListEnd = len(extData)
			}
			for q+3 <= nameListEnd {
				nameType := extData[q]
				q++
				nameLen := binary.BigEndian.Uint16(extData[q : q+2])
				q += 2
				name := extData[q : q+int(nameLen)]
				q += int(nameLen)
				if nameType == 0 {
					return normalizeDomain(string(name))
				}
			}
		}
	}
	return ""
}

func parseBackendNegResponse(resp []byte) (flags uint8, selected uint32, ok bool) {
	for i := 0; i+8 <= len(resp); i++ {
		if resp[i] == 0x02 && resp[i+2] == 0x08 && resp[i+3] == 0x00 {
			return resp[i+1], binary.LittleEndian.Uint32(resp[i+4 : i+8]), true
		}
	}
	return 0, 0, false
}
