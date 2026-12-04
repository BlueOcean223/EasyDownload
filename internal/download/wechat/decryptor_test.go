package wechat

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDecodeKey(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    uint64
		wantErr bool
	}{
		{"empty", "", 0, true},
		{"decimal", "123", 123, false},
		{"hexLower", "0x10", 16, false},
		{"hexUpper", "0Xff", 255, false},
		{"negative", "-1", ^uint64(0), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDecodeKey(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, got)
			}
		})
	}
}

func TestDecryptData_RoundTrip(t *testing.T) {
	orig := make([]byte, 4096)
	for i := range orig {
		orig[i] = byte(i % 251)
	}

	data := make([]byte, len(orig))
	copy(data, orig)

	const (
		encLen = 131072
		key    = uint64(0x123456789abcdef0)
	)

	DecryptData(data, encLen, key)
	DecryptData(data, encLen, key)

	if !bytes.Equal(data, orig) {
		t.Fatal("expected decrypt(encrypt(x)) to equal original")
	}
}

func buildSyntheticMP4(totalSize int) []byte {
	buf := make([]byte, totalSize)
	// ftyp box: 24 bytes
	binary.BigEndian.PutUint32(buf[0:4], 24)
	copy(buf[4:8], "ftyp")
	copy(buf[8:12], "isom")
	// moov box: 32 bytes
	binary.BigEndian.PutUint32(buf[24:28], 32)
	copy(buf[28:32], "moov")
	// mdat box covering remainder of file
	mdatSize := uint32(totalSize - 56)
	binary.BigEndian.PutUint32(buf[56:60], mdatSize)
	copy(buf[60:64], "mdat")
	for i := 64; i < totalSize; i++ {
		buf[i] = byte((i * 31) % 251)
	}
	return buf
}

func TestDecryptFile_LargeMP4PreservesTrailingBytesAndDecryptsPrefix(t *testing.T) {
	// Exceed mp4BoxScanLimit (4 MiB) to prove DecryptFile handles multi-MB files
	// via prefix-only in-place decryption while keeping trailing bytes intact.
	const totalSize = 5*1024*1024 + 777
	const key = uint64(987654321012345)

	plain := buildSyntheticMP4(totalSize)
	encrypted := make([]byte, len(plain))
	copy(encrypted, plain)
	DecryptData(encrypted, DefaultEncryptedLength, key)

	tmpPath := filepath.Join(t.TempDir(), "large.mp4")
	if err := os.WriteFile(tmpPath, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}

	vd := NewVideoDecryptor()
	if err := vd.DecryptFile(tmpPath, "987654321012345"); err != nil {
		t.Fatalf("DecryptFile failed: %v", err)
	}

	got, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("decrypted large MP4 does not match original plaintext byte-for-byte")
	}
}

func TestDecryptFile_WrongKeyLeavesFileUntouched(t *testing.T) {
	plain := buildSyntheticMP4(256 * 1024)
	encrypted := make([]byte, len(plain))
	copy(encrypted, plain)
	DecryptData(encrypted, DefaultEncryptedLength, 123456789)

	tmpPath := filepath.Join(t.TempDir(), "wrongkey.mp4")
	if err := os.WriteFile(tmpPath, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}

	vd := NewVideoDecryptor()
	if err := vd.DecryptFile(tmpPath, "999999999"); err == nil {
		t.Fatal("expected error for wrong decodeKey")
	}

	after, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, encrypted) {
		t.Fatal("failed DecryptFile must not modify the file on disk")
	}
}

func TestLooksLikeValidMP4BoxesWithTotalSize_Extended64BitBox(t *testing.T) {
	prefix := make([]byte, 128)
	// ftyp: 24 bytes
	binary.BigEndian.PutUint32(prefix[0:4], 24)
	copy(prefix[4:8], "ftyp")
	// 64-bit extended mdat box spanning 5 GiB
	const fiveGiB = int64(5) * 1024 * 1024 * 1024
	binary.BigEndian.PutUint32(prefix[24:28], 1)
	copy(prefix[28:32], "mdat")
	binary.BigEndian.PutUint64(prefix[32:40], uint64(fiveGiB-24))

	if !isLikelyValidContainerWithTotalSize(prefix, fiveGiB) {
		t.Fatal("expected 64-bit extended mdat box within totalSize to validate")
	}
	if isLikelyValidContainerWithTotalSize(prefix, fiveGiB-1024) {
		t.Fatal("expected oversized 64-bit mdat box exceeding totalSize to fail")
	}
}
