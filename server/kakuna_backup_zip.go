package server

import (
	"archive/zip"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"hash"
	"io"
	"os"
	"time"

	"golang.org/x/crypto/pbkdf2"
)

// Password-protected zip entries in the WinZip AES format (AE-2, AES-256), which 7-Zip, libarchive (bsdtar) and most
// archive tools open. archive/zip cannot encrypt, so the entry is compressed and encrypted here and written raw.

const kakunaZipAESMethod = 99

// kakunaZipAdd writes src to the archive as name, encrypted when password is set. tmpDir holds the encrypted entry
// while it is written, since its size goes in the header before the data.
func kakunaZipAdd(zw *zip.Writer, tmpDir, name string, src io.Reader, password string) error {
	modified := time.Now()
	if password == "" {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified})
		if err != nil {
			return err
		}
		_, err = io.Copy(w, src)
		return err
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	keys := pbkdf2.Key([]byte(password), salt, 1000, 32+32+2, sha1.New)
	encKey, authKey, verifier := keys[:32], keys[32:64], keys[64:]

	tmp, err := os.CreateTemp(tmpDir, "entry-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if _, err := tmp.Write(salt); err != nil {
		return err
	}
	if _, err := tmp.Write(verifier); err != nil {
		return err
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		return err
	}
	enc := &kakunaZipEncrypter{out: tmp, block: block, mac: hmac.New(sha1.New, authKey)}
	enc.counter[0] = 1
	fw, err := flate.NewWriter(enc, flate.DefaultCompression)
	if err != nil {
		return err
	}
	size, err := io.Copy(fw, src)
	if err != nil {
		return err
	}
	if err := fw.Close(); err != nil {
		return err
	}
	if _, err := tmp.Write(enc.mac.Sum(nil)[:10]); err != nil {
		return err
	}
	compressed, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}

	// The AES extra field: version 2 (AE-2, no CRC), vendor "AE", strength 3 (AES-256), then the real method.
	extra := make([]byte, 11)
	binary.LittleEndian.PutUint16(extra[0:], 0x9901)
	binary.LittleEndian.PutUint16(extra[2:], 7)
	binary.LittleEndian.PutUint16(extra[4:], 2)
	copy(extra[6:], "AE")
	extra[8] = 3
	binary.LittleEndian.PutUint16(extra[9:], zip.Deflate)

	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               name,
		Method:             kakunaZipAESMethod,
		Flags:              0x1,
		Modified:           modified,
		Extra:              extra,
		CompressedSize64:   uint64(compressed),
		UncompressedSize64: uint64(size),
	})
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = io.Copy(w, tmp)
	return err
}

// kakunaZipEncrypter is AES in counter mode with WinZip's little-endian counter, which crypto/cipher's CTR does not
// do. The authentication code covers the encrypted bytes.
type kakunaZipEncrypter struct {
	out     io.Writer
	block   cipher.Block
	mac     hash.Hash
	counter [16]byte
	stream  [16]byte
	used    int
}

func (e *kakunaZipEncrypter) Write(p []byte) (int, error) {
	c := make([]byte, len(p))
	for i, b := range p {
		if e.used == 0 || e.used == 16 {
			e.block.Encrypt(e.stream[:], e.counter[:])
			for j := range e.counter {
				e.counter[j]++
				if e.counter[j] != 0 {
					break
				}
			}
			e.used = 0
		}
		c[i] = b ^ e.stream[e.used]
		e.used++
	}
	e.mac.Write(c)
	return e.out.Write(c)
}
