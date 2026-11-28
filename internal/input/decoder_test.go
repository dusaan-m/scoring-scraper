package input

import (
	"bytes"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestDecodeTextUTF8(t *testing.T) {
	tests := []struct {
		name     string
		data     []byte
		wantText string
		wantEnc  string
	}{
		{
			name:     "plain UTF-8 Serbian",
			data:     []byte("čćžšđ ČĆŽŠĐ\r\nDrugi red\rTreći red"),
			wantText: "čćžšđ ČĆŽŠĐ\nDrugi red\nTreći red",
			wantEnc:  "UTF-8",
		},
		{
			name:     "UTF-8 BOM",
			data:     append([]byte{0xef, 0xbb, 0xbf}, []byte("čćžšđ")...),
			wantText: "čćžšđ",
			wantEnc:  "UTF-8 BOM",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotText, gotEnc, err := DecodeText(test.data)
			if err != nil {
				t.Fatalf("DecodeText() error = %v", err)
			}
			if gotText != test.wantText || gotEnc != test.wantEnc {
				t.Errorf("DecodeText() = (%q, %q), want (%q, %q)",
					gotText, gotEnc, test.wantText, test.wantEnc)
			}
		})
	}
}

func TestDecodeTextUTF16(t *testing.T) {
	tests := []struct {
		name    string
		bom     []byte
		encode  func(rune) []byte
		wantEnc string
	}{
		{
			name: "UTF-16LE",
			bom:  []byte{0xff, 0xfe},
			encode: func(char rune) []byte {
				return []byte{byte(char), byte(char >> 8)}
			},
			wantEnc: "UTF-16LE",
		},
		{
			name: "UTF-16BE",
			bom:  []byte{0xfe, 0xff},
			encode: func(char rune) []byte {
				return []byte{byte(char >> 8), byte(char)}
			},
			wantEnc: "UTF-16BE",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := append([]byte(nil), test.bom...)
			for _, char := range "čćžšđ\r\nZ" {
				data = append(data, test.encode(char)...)
			}
			gotText, gotEnc, err := DecodeText(data)
			if err != nil {
				t.Fatalf("DecodeText() error = %v", err)
			}
			if gotText != "čćžšđ\nZ" || gotEnc != test.wantEnc {
				t.Errorf("DecodeText() = (%q, %q), want (%q, %q)",
					gotText, gotEnc, "čćžšđ\nZ", test.wantEnc)
			}
		})
	}
}

func TestDecodeTextEightBitCharsets(t *testing.T) {
	serbian := "čćžšđČĆŽŠĐ"
	cp1250, err := charmap.Windows1250.NewEncoder().Bytes([]byte(serbian))
	if err != nil {
		t.Fatalf("encode Windows-1250 test data: %v", err)
	}
	windows1252 := []byte{0x93, 'E', 'u', 'r', 'o', ' ', 0x80, 0x94}
	iso8859 := []byte{'c', 'a', 'f', 0xe9, 0x81}

	tests := []struct {
		name     string
		data     []byte
		wantText string
		wantEnc  string
	}{
		{name: "Windows-1250 Serbian", data: cp1250, wantText: serbian, wantEnc: "Windows-1250"},
		{name: "Windows-1252 punctuation", data: windows1252, wantText: "“Euro €”", wantEnc: "Windows-1252"},
		{name: "ISO-8859-1 control byte", data: iso8859, wantText: "café\u0081", wantEnc: "ISO-8859-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotText, gotEnc, err := DecodeText(test.data)
			if err != nil {
				t.Fatalf("DecodeText() error = %v", err)
			}
			if gotText != test.wantText || gotEnc != test.wantEnc {
				t.Errorf("DecodeText() = (%q, %q), want (%q, %q)",
					gotText, gotEnc, test.wantText, test.wantEnc)
			}
		})
	}
}

func TestDecodeTextInvalidUTF8BOM(t *testing.T) {
	_, _, err := DecodeText([]byte{0xef, 0xbb, 0xbf, 0xff})
	if err == nil {
		t.Fatal("DecodeText() error = nil, want invalid UTF-8 BOM error")
	}
}

func TestDecodeTextIncompleteUTF16CodeUnit(t *testing.T) {
	_, _, err := DecodeText(bytes.Join([][]byte{{0xff, 0xfe}, {'a'}}, nil))
	if err == nil {
		t.Fatal("DecodeText() error = nil, want incomplete UTF-16 error")
	}
}
