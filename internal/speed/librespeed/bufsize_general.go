//go:build !router

package librespeed

// bufSize is one stream's read buffer and the upload block (brief M-17 5).
const bufSize = 64 << 10
