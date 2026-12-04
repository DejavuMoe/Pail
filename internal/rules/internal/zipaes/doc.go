// Package zip implements a trimmed WinZip AES-256 ZIP fork (from
// github.com/yeka/zip@03d6312748a9) kept exclusively for AES-256 archives in
// internal/rules. Do not import or bypass internal/rules wrapper checks:
// newDecryptionReader authenticates the full HMAC before decrypting, and
// callers must pass an immutable ReaderAt snapshot.
package zip
