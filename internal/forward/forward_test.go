package forward

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// The GET Object example from the AWS Signature Version 4 documentation for S3.
func TestSignV4MatchesAWSExample(t *testing.T) {
	u, _ := url.Parse("https://examplebucket.s3.amazonaws.com/test.txt")
	now := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	h := SignV4("GET", u, "us-east-1", "s3", "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", nil,
		map[string]string{"Range": "bytes=0-9"}, now)
	want := "Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if !strings.HasSuffix(h["Authorization"], want) {
		t.Fatalf("authorization = %s", h["Authorization"])
	}
	if !strings.Contains(h["Authorization"], "SignedHeaders=host;range;x-amz-content-sha256;x-amz-date") {
		t.Errorf("signed headers = %s", h["Authorization"])
	}
}
