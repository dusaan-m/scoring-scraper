package input

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// DecodeText detects common spreadsheet text encodings and returns normalized UTF-8.
func DecodeText(data []byte) (text string, encodingName string, err error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		data = data[3:]
		if !utf8.Valid(data) {
			return "", "", fmt.Errorf("input has a UTF-8 BOM but contains invalid UTF-8")
		}
		text, encodingName = string(data), "UTF-8 BOM"
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		text, err = decodeUTF16(data[2:], unicode.LittleEndian)
		encodingName = "UTF-16LE"
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		text, err = decodeUTF16(data[2:], unicode.BigEndian)
		encodingName = "UTF-16BE"
	case utf8.Valid(data):
		text, encodingName = string(data), "UTF-8"
	default:
		text, encodingName = decodeEightBit(data)
	}
	if err != nil {
		return "", "", err
	}
	return normalizeLineEndings(text), encodingName, nil
}

func decodeUTF16(data []byte, order unicode.Endianness) (string, error) {
	if len(data)%2 != 0 {
		return "", fmt.Errorf("UTF-16 input has an incomplete code unit")
	}
	decoder := unicode.UTF16(order, unicode.IgnoreBOM).NewDecoder()
	decoded, err := decoder.Bytes(data)
	if err != nil {
		return "", fmt.Errorf("decode UTF-16 input: %w", err)
	}
	return string(decoded), nil
}

func decodeEightBit(data []byte) (string, string) {
	cp1250 := decodeCharmap(data, charmap.Windows1250)
	if hasCentralEuropeanLetters(cp1250) {
		return cp1250, "Windows-1250"
	}

	hasC1Byte := false
	hasUndefinedWindows1252Byte := false
	for _, b := range data {
		if b >= 0x80 && b <= 0x9f {
			hasC1Byte = true
			switch b {
			case 0x81, 0x8d, 0x8f, 0x90, 0x9d:
				hasUndefinedWindows1252Byte = true
			}
		}
	}
	if hasUndefinedWindows1252Byte {
		return decodeCharmap(data, charmap.ISO8859_1), "ISO-8859-1"
	}
	if hasC1Byte {
		return decodeCharmap(data, charmap.Windows1252), "Windows-1252"
	}
	return cp1250, "Windows-1250"
}

func decodeCharmap(data []byte, charset *charmap.Charmap) string {
	decoded, _ := charset.NewDecoder().Bytes(data)
	return string(decoded)
}

func hasCentralEuropeanLetters(text string) bool {
	const letters = "ĄąĆćĘęŁłŃńÓóŚśŹźŻżČčŠšŽžĐđ"
	for _, char := range text {
		if strings.ContainsRune(letters, char) {
			return true
		}
	}
	return false
}

func normalizeLineEndings(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}
