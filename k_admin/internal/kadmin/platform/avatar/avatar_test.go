package avatar

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"strings"
	"testing"
)

func TestRenderDefaultPNGProducesValid64x64Image(t *testing.T) {
	raw, err := RenderDefaultPNG("alice")
	if err != nil {
		t.Fatalf("RenderDefaultPNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	bounds := img.Bounds()
	if bounds.Dx() != 64 || bounds.Dy() != 64 {
		t.Fatalf("bounds = %v, want 64x64", bounds)
	}
}

func TestProvisionDefaultWritesPureMinIOURLAndDegradesGracefully(t *testing.T) {
	t.Setenv("KADMIN_MINIO_ENABLED", "true")
	t.Setenv("KADMIN_MINIO_BUCKET", "ptmj")
	t.Setenv("KADMIN_MINIO_PUBLIC_BASE", "http://files.example.com:29000")

	origPut, origDel := PutDefaultObject, DeleteDefaultObject
	t.Cleanup(func() {
		PutDefaultObject = origPut
		DeleteDefaultObject = origDel
	})

	var uploadedKey string
	var deletedKey string
	PutDefaultObject = func(_ context.Context, objectKey string, body []byte, contentType string) (string, error) {
		if contentType != "image/png" || len(body) == 0 {
			t.Fatalf("unexpected upload contentType=%q size=%d", contentType, len(body))
		}
		uploadedKey = objectKey
		return "http://files.example.com:29000/ptmj/" + objectKey, nil
	}
	DeleteDefaultObject = func(_ context.Context, objectKey string) error {
		deletedKey = objectKey
		return nil
	}

	url, warn, cleanup := ProvisionDefaultWithCleanup(context.Background(), "alice")
	if warn != "" {
		t.Fatalf("unexpected warning: %s", warn)
	}
	if !strings.HasPrefix(url, "http://files.example.com:29000/ptmj/avatars/datum/default/") || !strings.HasSuffix(url, ".png") {
		t.Fatalf("pure MinIO URL = %q", url)
	}
	cleanup()
	if deletedKey != uploadedKey {
		t.Fatalf("cleanup deleted %q, want %q", deletedKey, uploadedKey)
	}

	// 模拟公网基址过长导致生成的 URL 超过 varchar(255)：应自动清理孤儿对象并平滑降级为空头像。
	PutDefaultObject = func(_ context.Context, objectKey string, _ []byte, _ string) (string, error) {
		uploadedKey = objectKey
		return "http://files.example.com:29000/ptmj/" + strings.Repeat("a", 240) + "/" + objectKey, nil
	}
	deletedKey = ""
	overlongURL, overlongWarn := ProvisionDefault(context.Background(), "charlie")
	if overlongURL != "" || overlongWarn == "" || deletedKey != uploadedKey {
		t.Fatalf("expected overlong avatar URL cleanup+degradation, got url=%q warn=%q deleted=%q", overlongURL, overlongWarn, deletedKey)
	}

	// 模拟 MinIO 不可达：应返回空地址与降级提示，绝不阻断调用方。
	PutDefaultObject = func(_ context.Context, _ string, _ []byte, _ string) (string, error) {
		return "", errors.New("minio unreachable")
	}
	degradedURL, degradedWarn := ProvisionDefault(context.Background(), "bob")
	if degradedURL != "" || degradedWarn == "" {
		t.Fatalf("expected graceful degradation, got url=%q warn=%q", degradedURL, degradedWarn)
	}
}

func TestResolveForReadAndNormalizeForWriteHandleLegacyShapes(t *testing.T) {
	t.Setenv("KADMIN_MINIO_BUCKET", "ptmj")
	t.Setenv("KADMIN_MINIO_PUBLIC_BASE", "http://files.example.com:29000")

	readCases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"literal null", "null", ""},
		{"concatenated local+minio", "http://127.0.0.1:8080/prod-api/http://minio:9000/ptmj/avatars/u1.png", "http://files.example.com:29000/ptmj/avatars/u1.png"},
		{"dev-api+minio", "/dev-api/http://127.0.0.1:29000/ptmj/avatars/u2.png", "http://files.example.com:29000/ptmj/avatars/u2.png"},
		{"minio scheme", "minio://ptmj/avatars/u3.png", "http://files.example.com:29000/ptmj/avatars/u3.png"},
		{"pure internal minio host on read", "http://minio:9000/ptmj/avatars/u4.png", "http://files.example.com:29000/ptmj/avatars/u4.png"},
		{"local fallback upload", "/api/uploads/avatars/datum/20260901/a.png", "/api/uploads/avatars/datum/20260901/a.png"},
		{"legacy ruoyi relative with proxy prefix", "/dev-api/profile/upload/2025/09/a.jpg", "/profile/upload/2025/09/a.jpg"},
	}
	for _, tc := range readCases {
		t.Run("read_"+tc.name, func(t *testing.T) {
			if got := ResolveForRead(tc.in); got != tc.want {
				t.Fatalf("ResolveForRead(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	writeCases := []struct {
		name string
		in   string
		want string
	}{
		{"concatenated unified to pure minio", "http://localhost:8080/http://127.0.0.1:9000/ptmj/avatars/u1.png", "http://files.example.com:29000/ptmj/avatars/u1.png"},
		{"internal minio host unified", "http://minio:9000/ptmj/avatars/u2.png", "http://files.example.com:29000/ptmj/avatars/u2.png"},
		{"minio scheme unified", "minio://ptmj/avatars/u3.png", "http://files.example.com:29000/ptmj/avatars/u3.png"},
		{"plain relative preserved", "/avatar/new.png", "/avatar/new.png"},
	}
	for _, tc := range writeCases {
		t.Run("write_"+tc.name, func(t *testing.T) {
			if got := NormalizeForWrite(tc.in); got != tc.want {
				t.Fatalf("NormalizeForWrite(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
