// Package xzcrypt implements xzdrive's encrypted file format (v1) and key handling.
//
// Key hierarchy:
//
//   - DEK: random 256-bit key per file, wrapped by the KEK and stored in the
//     file's own header, so a file can be decrypted with the KEK alone.
//   - KEK: random 256-bit master key with an 8-byte ID. It is never stored in
//     plaintext; it is sealed by a passphrase (Argon2id) and/or a raw key file.
//
// File layout (all integers big-endian):
//
//	header (HeaderSize = 116 bytes)
//	  magic      4   "XZD" 0x01 (0x01 = format version)
//	  kek_id     8
//	  file_id   16   random
//	  wrap_nonce 24  XChaCha20-Poly1305 nonce for the wrapped DEK
//	  wrapped   48   DEK (32) + tag (16), AAD = magic||kek_id||file_id
//	  nonce_pfx 16   random prefix for chunk nonces
//	body
//	  chunk*         plaintext split into ChunkSize pieces, each sealed with
//	                 XChaCha20-Poly1305 under the DEK:
//	                 nonce = nonce_pfx || uint64(index)
//	                 AAD   = file_id || uint64(index) || is_last(1 byte)
//
// There is always at least one chunk; an empty file has one empty final chunk.
// Only the final chunk may be shorter than ChunkSize, and it is never empty
// unless the whole file is empty. This makes the encoding canonical, so the
// plaintext size follows from the ciphertext size alone (see PlaintextSize).
//
// The path is deliberately not authenticated, so renames on the remote don't
// break decryption. file_id in the AAD prevents moving chunks between files;
// the is_last flag prevents truncation and extension.
package xzcrypt
