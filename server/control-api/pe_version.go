package main

import (
	"encoding/binary"
	"os"
	"strconv"
	"strings"
)

const (
	rtVersionResource = 16
	peDirResource     = 2
)

type peSection struct {
	virtualAddress uint32
	virtualSize    uint32
	rawSize        uint32
	rawOffset      uint32
}

func windowsExecutableVersion(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	resourceRVA, sections, ok := peResourceDirectory(data)
	if !ok {
		return "", false
	}
	resourceOffset, ok := peRVAOffset(resourceRVA, sections)
	if !ok {
		return "", false
	}
	versionData, ok := peVersionResource(data, resourceOffset, resourceRVA, sections)
	if !ok {
		return "", false
	}
	version, ok := fixedFileInfoVersion(versionData)
	if !ok {
		return "", false
	}
	return version, true
}

func peResourceDirectory(data []byte) (uint32, []peSection, bool) {
	if len(data) < 0x40 || string(data[:2]) != "MZ" {
		return 0, nil, false
	}
	peOffset := int(readU32(data, 0x3c))
	if peOffset <= 0 || peOffset+24 > len(data) || string(data[peOffset:peOffset+4]) != "PE\x00\x00" {
		return 0, nil, false
	}
	fileHeader := peOffset + 4
	sectionCount := int(readU16(data, fileHeader+2))
	optionalSize := int(readU16(data, fileHeader+16))
	optionalOffset := fileHeader + 20
	if optionalOffset+optionalSize > len(data) {
		return 0, nil, false
	}
	magic := readU16(data, optionalOffset)
	dataDirectoryOffset := optionalOffset + 96
	if magic == 0x20b {
		dataDirectoryOffset = optionalOffset + 112
	} else if magic != 0x10b {
		return 0, nil, false
	}
	resourceDirOffset := dataDirectoryOffset + peDirResource*8
	if resourceDirOffset+8 > optionalOffset+optionalSize || resourceDirOffset+8 > len(data) {
		return 0, nil, false
	}
	resourceRVA := readU32(data, resourceDirOffset)
	if resourceRVA == 0 {
		return 0, nil, false
	}

	sectionOffset := optionalOffset + optionalSize
	if sectionOffset+sectionCount*40 > len(data) {
		return 0, nil, false
	}
	sections := make([]peSection, 0, sectionCount)
	for i := 0; i < sectionCount; i++ {
		offset := sectionOffset + i*40
		sections = append(sections, peSection{
			virtualSize:    readU32(data, offset+8),
			virtualAddress: readU32(data, offset+12),
			rawSize:        readU32(data, offset+16),
			rawOffset:      readU32(data, offset+20),
		})
	}
	return resourceRVA, sections, true
}

func peVersionResource(data []byte, resourceOffset int, resourceRVA uint32, sections []peSection) ([]byte, bool) {
	typeOffset, ok := findResourceEntry(data, resourceOffset, resourceOffset, rtVersionResource)
	if !ok {
		return nil, false
	}
	nameOffset, ok := firstResourceChild(data, resourceOffset, typeOffset)
	if !ok {
		return nil, false
	}
	langOffset, ok := firstResourceChild(data, resourceOffset, nameOffset)
	if !ok || langOffset+16 > len(data) {
		return nil, false
	}
	dataRVA := readU32(data, langOffset)
	size := int(readU32(data, langOffset+4))
	if size <= 0 {
		return nil, false
	}
	fileOffset, ok := peRVAOffset(dataRVA, sections)
	if !ok || fileOffset+size > len(data) {
		return nil, false
	}
	_ = resourceRVA
	return data[fileOffset : fileOffset+size], true
}

func findResourceEntry(data []byte, baseOffset, dirOffset int, id uint32) (int, bool) {
	if dirOffset+16 > len(data) {
		return 0, false
	}
	named := int(readU16(data, dirOffset+12))
	ids := int(readU16(data, dirOffset+14))
	entryOffset := dirOffset + 16
	for i := 0; i < named+ids; i++ {
		offset := entryOffset + i*8
		if offset+8 > len(data) {
			return 0, false
		}
		name := readU32(data, offset)
		next := readU32(data, offset+4)
		if name&0x80000000 == 0 && name == id && next&0x80000000 != 0 {
			return baseOffset + int(next&0x7fffffff), true
		}
	}
	return 0, false
}

func firstResourceChild(data []byte, baseOffset, dirOffset int) (int, bool) {
	if dirOffset+24 > len(data) {
		return 0, false
	}
	named := int(readU16(data, dirOffset+12))
	ids := int(readU16(data, dirOffset+14))
	if named+ids == 0 {
		return 0, false
	}
	entryOffset := dirOffset + 16
	next := readU32(data, entryOffset+4)
	if next&0x80000000 != 0 {
		return baseOffset + int(next&0x7fffffff), true
	}
	return baseOffset + int(next), true
}

func fixedFileInfoVersion(data []byte) (string, bool) {
	for offset := 0; offset+24 <= len(data); offset += 4 {
		if readU32(data, offset) != 0xFEEF04BD {
			continue
		}
		productMS := readU32(data, offset+16)
		productLS := readU32(data, offset+20)
		if productMS == 0 && productLS == 0 {
			productMS = readU32(data, offset+8)
			productLS = readU32(data, offset+12)
		}
		parts := []int{
			int(productMS >> 16),
			int(productMS & 0xffff),
			int(productLS >> 16),
			int(productLS & 0xffff),
		}
		return normalizeFixedVersion(parts), true
	}
	return "", false
}

func normalizeFixedVersion(parts []int) string {
	for len(parts) > 3 && parts[len(parts)-1] == 0 {
		parts = parts[:len(parts)-1]
	}
	out := make([]string, len(parts))
	for i, part := range parts {
		out[i] = strconv.Itoa(part)
	}
	return strings.Join(out, ".")
}

func peRVAOffset(rva uint32, sections []peSection) (int, bool) {
	for _, section := range sections {
		size := section.rawSize
		if section.virtualSize > size {
			size = section.virtualSize
		}
		if rva >= section.virtualAddress && rva < section.virtualAddress+size {
			return int(section.rawOffset + (rva - section.virtualAddress)), true
		}
	}
	return 0, false
}

func readU16(data []byte, offset int) uint16 {
	if offset < 0 || offset+2 > len(data) {
		return 0
	}
	return binary.LittleEndian.Uint16(data[offset:])
}

func readU32(data []byte, offset int) uint32 {
	if offset < 0 || offset+4 > len(data) {
		return 0
	}
	return binary.LittleEndian.Uint32(data[offset:])
}
