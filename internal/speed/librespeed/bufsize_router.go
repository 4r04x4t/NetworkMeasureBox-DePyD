//go:build router

package librespeed

// bufSize is one stream's read buffer and the upload block on the router (RTFIX3, fault 6): a
// quarter of the general build's, as every KiB of nmbd's heap counts on the 25 MB router.
const bufSize = 16 << 10
