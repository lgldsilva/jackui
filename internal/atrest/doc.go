// Package atrest implements JackUI's at-rest container format for media stored
// on encrypted mounts. It is pure logic: no database, no configuration, no
// network. The caller supplies the keys; the database decides who holds them
// (internal/vault).
//
// # Format v1
//
// A file is a fixed 4096-byte header followed by fixed-size protected units:
//
//	[ header 4096 ][ unit 0 ][ unit 1 ] ... [ unit N-1 ]
//
// The header records the magic "JENC", the format version, the plaintext size,
// a random file identity, the unit size and the file key sealed under the
// mount's scope key. The file identity is stable across rename/move and is what
// shares bind to; it never depends on the path or the database, so a file stays
// openable after being moved by hand.
//
// A unit holds UnitSize plaintext bytes, zero padded in the last unit, sealed
// with AES-256-GCM under a fresh random nonce and an AAD binding the file
// identity and unit index. Unit n starts at 4096+n*(UnitSize+28), so plaintext
// offsets map to disk offsets arithmetically. A unit is sealed when its piece is
// completed (whole unit) or when it is a piece boundary (zero padded); a
// partially written unit stays in memory until then. Reads of a never-written
// unit return zeros, like a sparse file. That is what lets a torrent encrypt
// pieces as they arrive out of order without ever leaving plaintext on the
// mount.
//
// # Names
//
// On an encrypted mount the on-disk name of an entry is
// base64url(HMAC-SHA256(nameKey, dirID || 0x00 || name))[:22]. It is fixed
// length (no long-name limits), differs for the same name under different
// parents, and reveals nothing without the key. Each directory carries a sealed
// marker (.jenc) with its own stable identity and a sealed index (.jenc.idx)
// mapping on-disk names back to plaintext names for listing. Because a child's
// digest is derived from its parent's identity, moving or renaming a directory
// rewrites only the moved directory's own name.
//
// # Failure model
//
// Everything fails closed. An unknown version, a tampered header, a failed tag
// or a wrong key is an error; there is no plaintext fallback and no "best
// effort" decode.
package atrest
