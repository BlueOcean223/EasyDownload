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

func buildMP4WithLargeMoovSpanning128KiB(totalSize int) []byte {
	buf := make([]byte, totalSize)
	// ftyp box: 24 bytes [0..24)
	binary.BigEndian.PutUint32(buf[0:4], 24)
	copy(buf[4:8], "ftyp")
	copy(buf[8:12], "isom")

	// moov box spanning well past 128 KiB: [24..300024) (300,000 bytes)
	const moovOff = 24
	const moovSize = 300000
	binary.BigEndian.PutUint32(buf[moovOff:moovOff+4], moovSize)
	copy(buf[moovOff+4:moovOff+8], "moov")

	// Child 1: mvhd [32..140)
	childOff := moovOff + 8
	const mvhdSize = 108
	binary.BigEndian.PutUint32(buf[childOff:childOff+4], mvhdSize)
	copy(buf[childOff+4:childOff+8], "mvhd")
	childOff += mvhdSize

	// Child 2: trak #1 spanning across 128 KiB (131072): [140..160140)
	const trak1Size = 160000
	binary.BigEndian.PutUint32(buf[childOff:childOff+4], trak1Size)
	copy(buf[childOff+4:childOff+8], "trak")
	// Inside trak #1, place tkhd before 128 KiB and mdia after 128 KiB
	tkhdOff := childOff + 8
	const tkhdSize = 132000
	binary.BigEndian.PutUint32(buf[tkhdOff:tkhdOff+4], tkhdSize)
	copy(buf[tkhdOff+4:tkhdOff+8], "tkhd")
	mdiaOff := tkhdOff + tkhdSize
	mdiaSize := uint32(trak1Size - 8 - tkhdSize)
	binary.BigEndian.PutUint32(buf[mdiaOff:mdiaOff+4], mdiaSize)
	copy(buf[mdiaOff+4:mdiaOff+8], "mdia")
	childOff += trak1Size

	// Child 3: trak #2 starting AFTER 128 KiB: [160140..280140)
	const trak2Size = 120000
	binary.BigEndian.PutUint32(buf[childOff:childOff+4], trak2Size)
	copy(buf[childOff+4:childOff+8], "trak")
	childOff += trak2Size

	// Child 4: udta filling remainder of moov: [280140..300024)
	udtaSize := uint32((moovOff + moovSize) - childOff)
	binary.BigEndian.PutUint32(buf[childOff:childOff+4], udtaSize)
	copy(buf[childOff+4:childOff+8], "udta")

	// mdat box covering remainder of file: [300024..totalSize)
	mdatOff := moovOff + moovSize
	mdatSize := uint32(totalSize - mdatOff)
	binary.BigEndian.PutUint32(buf[mdatOff:mdatOff+4], mdatSize)
	copy(buf[mdatOff+4:mdatOff+8], "mdat")
	for i := mdatOff + 8; i < totalSize; i++ {
		buf[i] = byte((i * 17) % 251)
	}
	return buf
}

func TestDecryptFile_512KiBEncLenWithMoovSpanning128KiB(t *testing.T) {
	const totalSize = 1024 * 1024
	const encLen = 512 * 1024
	const key = uint64(55667788990011)

	plain := buildMP4WithLargeMoovSpanning128KiB(totalSize)
	encrypted := make([]byte, len(plain))
	copy(encrypted, plain)
	DecryptData(encrypted, encLen, key)

	// Confirm 128 KiB decryption alone MUST NOT pass MP4 box validation.
	try128 := make([]byte, len(encrypted))
	copy(try128, encrypted)
	DecryptData(try128, DefaultEncryptedLength, key)
	if isLikelyValidContainerWithPrefix(try128, int64(totalSize), DefaultEncryptedLength) {
		t.Fatal("128 KiB candidate must not false-positive when moov spans past 128 KiB and actual encLen is 512 KiB")
	}

	tmpPath := filepath.Join(t.TempDir(), "enc512k.mp4")
	if err := os.WriteFile(tmpPath, encrypted, 0o600); err != nil {
		t.Fatal(err)
	}

	vd := NewVideoDecryptor()
	prefix, size, err := vd.DecryptPrefix(tmpPath, "55667788990011")
	if err != nil {
		t.Fatalf("DecryptPrefix failed for 512 KiB encrypted video: %v", err)
	}
	if size != totalSize {
		t.Fatalf("expected size %d, got %d", totalSize, size)
	}
	if len(prefix) != encLen {
		t.Fatalf("expected decrypted prefix length %d (512 KiB), got %d", encLen, len(prefix))
	}
	if !bytes.Equal(prefix, plain[:encLen]) {
		t.Fatal("decrypted 512 KiB prefix does not match plaintext byte-for-byte")
	}

	if err := vd.DecryptFile(tmpPath, "55667788990011"); err != nil {
		t.Fatalf("DecryptFile failed: %v", err)
	}
	got, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("DecryptFile output for 512 KiB encrypted video does not match original plaintext")
	}
}
