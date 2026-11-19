package main

import (
	"flag"
	"fmt"
	"io"
	"regexp"
	"time"
)

// The package version of a build from git (brief RT-1043a3 6.3, S3): 0.0.0~<commit time, UTC,
// YYYYMMDDHHMMSS>.g<12 hex digits of the commit>. opkg compares digit runs as numbers and sorts
// '~' before everything, so a later commit is newer and any release 0.1.0 is newer than all.
const (
	versionBase   = "0.0.0"
	versionLayout = "20060102150405"
	hashDigits    = 12
)

var hashRE = regexp.MustCompile(`^[0-9a-f]{12}$`)

// buildVersion makes the version string; the hash must be 12 lower-case hex digits and the
// time not before 1970.
func buildVersion(commit time.Time, hash string) (string, error) {
	if !hashRE.MatchString(hash) {
		return "", fmt.Errorf("hash %q is not %d lower-case hex digits", hash, hashDigits)
	}
	if commit.Unix() < 0 {
		return "", fmt.Errorf("commit time %d is before 1970", commit.Unix())
	}
	v := versionBase + "~" + commit.UTC().Format(versionLayout) + ".g" + hash
	if !versionRE.MatchString(v) {
		return "", fmt.Errorf("version %q does not fit the control field rule", v)
	}
	return v, nil
}

func cmdVersion(args []string, stdout io.Writer) error {
	fset := flag.NewFlagSet("version", flag.ContinueOnError)
	hash := fset.String("hash", "", "")
	unix := fset.Int64("time", -1, "")
	if err := parse(fset, args, hash); err != nil || *unix < 0 {
		return fmt.Errorf("%w: version needs -time UNIX -hash HEX", errUsage)
	}
	v, err := buildVersion(time.Unix(*unix, 0), *hash)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, v)
	return err
}
