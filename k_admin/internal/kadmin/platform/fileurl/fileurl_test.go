package fileurl

import (
	"errors"
	"strings"
	"testing"
)

func newTestBuilder(t *testing.T) *Builder {
	t.Helper()
	builder, err := NewBuilder("ptmj", "http://files.example.com:29000/")
	if err != nil {
		t.Fatalf("NewBuilder: %v", err)
	}
	return builder
}

func TestBuilderComposesPublicURLs(t *testing.T) {
	builder := newTestBuilder(t)
	cases := []struct{ key, want string }{
		{"科目/学校/2024/试卷 final.docx", "http://files.example.com:29000/ptmj/%E7%A7%91%E7%9B%AE/%E5%AD%A6%E6%A0%A1/2024/%E8%AF%95%E5%8D%B7%20final.docx"},
		{"/leading/slash.pdf", "http://files.example.com:29000/ptmj/leading/slash.pdf"},
		{"../escape/normalized.txt", "http://files.example.com:29000/ptmj/escape/normalized.txt"},
	}
	for _, item := range cases {
		got, err := builder.ObjectURL(item.key)
		if err != nil {
			t.Fatalf("ObjectURL(%q): %v", item.key, err)
		}
		if got != item.want {
			t.Fatalf("ObjectURL(%q) = %q, want %q", item.key, got, item.want)
		}
	}
	if builder.MustObjectURL("bad\x00key") != "" {
		t.Fatal("invalid key should render empty via MustObjectURL")
	}
	if builder.Bucket() != "ptmj" {
		t.Fatalf("Bucket = %q", builder.Bucket())
	}
}

func TestNewBuilderValidatesInput(t *testing.T) {
	if _, err := NewBuilder("ptmj", ""); err == nil {
		t.Fatal("empty public base should fail")
	}
	if _, err := NewBuilder("ptmj", "::::"); err == nil {
		t.Fatal("invalid public base should fail")
	}
	builder, err := NewBuilder("/ptmj/", "http://files.example.com:29000/base")
	if err != nil {
		t.Fatalf("NewBuilder: %v", err)
	}
	if !strings.HasPrefix(builder.MustObjectURL("a.pdf"), "http://files.example.com:29000/base/ptmj/a.pdf") {
		t.Fatalf("prefix path not preserved: %s", builder.MustObjectURL("a.pdf"))
	}
}

func TestFromEnvRequiresPublicBase(t *testing.T) {
	if _, err := FromEnv(func(key, fallback string) string {
		if key == "KADMIN_MINIO_BUCKET" {
			return "ptmj"
		}
		return fallback
	}); err == nil {
		t.Fatal("FromEnv without KADMIN_MINIO_PUBLIC_BASE should fail")
	}
	builder, err := FromEnv(func(key, fallback string) string {
		if key == "KADMIN_MINIO_BUCKET" {
			return "ptmj"
		}
		if key == "KADMIN_MINIO_PUBLIC_BASE" {
			return "http://127.0.0.1:29000"
		}
		return fallback
	})
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if builder.Bucket() != "ptmj" {
		t.Fatalf("Bucket = %q", builder.Bucket())
	}
}

func TestParseAcceptsAnyStoredHostForm(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		bucket string
		key    string
	}{
		{"legacy internal host", "http://minio:9000/ptmj/%E7%A7%91%E7%9B%AE/exam.pdf", "ptmj", "科目/exam.pdf"},
		{"legacy loopback", "http://127.0.0.1:9000/ptmj/a b.pdf", "ptmj", "a b.pdf"},
		{"current public form", "https://files.example.com/ptmj/math/exam.pdf?x=1", "ptmj", "math/exam.pdf"},
		{"minio scheme", "minio://ptmj/科目/exam.pdf", "ptmj", "科目/exam.pdf"},
		{"minio scheme encoded", "minio://ptmj/%E7%A7%91%E7%9B%AE/exam.pdf", "ptmj", "科目/exam.pdf"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			bucket, key, err := Parse(item.in)
			if err != nil {
				t.Fatalf("Parse(%q): %v", item.in, err)
			}
			if bucket != item.bucket || key != item.key {
				t.Fatalf("Parse(%q) = (%q, %q), want (%q, %q)", item.in, bucket, key, item.bucket, item.key)
			}
		})
	}
}

func TestParseRejectsUnsupportedValues(t *testing.T) {
	for _, value := range []string{"", "   ", "/uploads/relative.pdf", "data:image/png;base64,AAAA", "http://host/only-bucket"} {
		if _, _, err := Parse(value); !errors.Is(err, ErrUnsupportedURL) {
			t.Fatalf("Parse(%q) error = %v, want ErrUnsupportedURL", value, err)
		}
	}
}

// TestWriteThenParseRoundTrip pins the end-to-end contract: whatever the
// builder writes must parse back to the same bucket/object pair.
func TestWriteThenParseRoundTrip(t *testing.T) {
	builder := newTestBuilder(t)
	const key = "科目/学校/2024/试卷 final.docx"
	stored, err := builder.ObjectURL(key)
	if err != nil {
		t.Fatalf("ObjectURL: %v", err)
	}
	bucket, parsedKey, err := Parse(stored)
	if err != nil {
		t.Fatalf("Parse(%q): %v", stored, err)
	}
	if bucket != builder.Bucket() || parsedKey != key {
		t.Fatalf("round trip = (%q, %q), want (%q, %q)", bucket, parsedKey, builder.Bucket(), key)
	}
}

func TestParseExtractsLegacyConcatenatedObjectURLs(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		bucket string
		key    string
	}{
		{
			name:   "local host slash minio url",
			in:     "http://127.0.0.1:8080/http://127.0.0.1:9000/ptmj/avatars/u1.png",
			bucket: "ptmj",
			key:    "avatars/u1.png",
		},
		{
			name:   "local host prod-api minio url",
			in:     "http://localhost:8080/prod-api/http://minio:9000/ptmj/%E5%A4%B4%E5%83%8F/u2.png",
			bucket: "ptmj",
			key:    "头像/u2.png",
		},
		{
			name:   "direct host concatenation without slash",
			in:     "http://localhost:8080http://127.0.0.1:29000/ptmj/avatars/u3.png",
			bucket: "ptmj",
			key:    "avatars/u3.png",
		},
		{
			name:   "dev-api prefix plus minio http url",
			in:     "/dev-api/http://127.0.0.1:29000/ptmj/avatars/u4.png",
			bucket: "ptmj",
			key:    "avatars/u4.png",
		},
		{
			name:   "stage-api prefix plus minio scheme",
			in:     "/stage-api/minio://ptmj/avatars/u5.png",
			bucket: "ptmj",
			key:    "avatars/u5.png",
		},
		{
			name:   "percent encoded inner minio url",
			in:     "http://127.0.0.1:8080/http%3A%2F%2Fminio%3A9000%2Fptmj%2Favatars%2Fu6.png",
			bucket: "ptmj",
			key:    "avatars/u6.png",
		},
		{
			name:   "query string redirect url is not mistaken for embedded object",
			in:     "https://files.example.com/ptmj/avatars/real.png?redirect=http://evil.example.com/other/fake.png",
			bucket: "ptmj",
			key:    "avatars/real.png",
		},
		{
			name:   "unicode characters whose lowercase changes utf8 byte length never shift offsets or panic",
			in:     "https://files.example.com/ptmj/İȺ/http://evil.example.com/other/fake.png",
			bucket: "ptmj",
			key:    "İȺ/http:/evil.example.com/other/fake.png",
		},
		{
			name:   "concatenated prefix with unicode object key parses cleanly",
			in:     "http://127.0.0.1:8080/prod-api/http://minio:9000/ptmj/İȺ头像/u7.png",
			bucket: "ptmj",
			key:    "İȺ头像/u7.png",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			bucket, key, err := Parse(item.in)
			if err != nil {
				t.Fatalf("Parse(%q): %v", item.in, err)
			}
			if bucket != item.bucket || key != item.key {
				t.Fatalf("Parse(%q) = (%q, %q), want (%q, %q)", item.in, bucket, key, item.bucket, item.key)
			}
		})
	}
}
