package drivecrypt

import "crypto/cipher"

// emeEncrypt is EME (ECB-Mix-ECB, Halevi–Rogaway) encryption as rclone uses
// it for names (github.com/rfjakob/eme). in is a whole number of AES blocks.
func emeEncrypt(bc cipher.Block, tweak, in []byte) []byte {
	const bs = 16
	m := len(in) / bs
	out := make([]byte, len(in))
	l := tabulateL(bc, m)
	tmp := make([]byte, bs)
	for j := 0; j < m; j++ {
		xorBlock(tmp, in[j*bs:(j+1)*bs], l[j])
		bc.Encrypt(out[j*bs:(j+1)*bs], tmp) // NOSONAR: raw AES block op inside EME, a wide-block mode (rclone crypt name format), not ECB
	}
	mp := make([]byte, bs)
	xorBlock(mp, out[:bs], tweak)
	for j := 1; j < m; j++ {
		xorBlock(mp, mp, out[j*bs:(j+1)*bs])
	}
	mc := make([]byte, bs)
	bc.Encrypt(mc, mp) // NOSONAR: raw AES block op inside EME, a wide-block mode (rclone crypt name format), not ECB
	mm := make([]byte, bs)
	xorBlock(mm, mp, mc)
	for j := 1; j < m; j++ {
		double(mm)
		xorBlock(out[j*bs:(j+1)*bs], out[j*bs:(j+1)*bs], mm)
	}
	first := make([]byte, bs)
	xorBlock(first, mc, tweak)
	for j := 1; j < m; j++ {
		xorBlock(first, first, out[j*bs:(j+1)*bs])
	}
	copy(out[:bs], first)
	for j := 0; j < m; j++ {
		blk := out[j*bs : (j+1)*bs]
		bc.Encrypt(blk, blk) // NOSONAR: raw AES block op inside EME, a wide-block mode (rclone crypt name format), not ECB
		xorBlock(blk, blk, l[j])
	}
	return out
}

// tabulateL returns 2·L, 4·L, … for L = E(0), in EME's little-endian GF(2^128).
func tabulateL(bc cipher.Block, m int) [][]byte {
	li := make([]byte, 16)
	bc.Encrypt(li, make([]byte, 16)) // NOSONAR: raw AES block op inside EME, a wide-block mode (rclone crypt name format), not ECB
	table := make([][]byte, m)
	for i := range table {
		double(li)
		table[i] = append([]byte(nil), li...)
	}
	return table
}

// double multiplies b by x in GF(2^128) (EME's byte order).
func double(b []byte) {
	carry := b[15] >= 128
	for j := 15; j > 0; j-- {
		b[j] = b[j]<<1 | b[j-1]>>7
	}
	b[0] <<= 1
	if carry {
		b[0] ^= 135
	}
}

func xorBlock(dst, a, b []byte) {
	for i := range dst {
		dst[i] = a[i] ^ b[i]
	}
}
