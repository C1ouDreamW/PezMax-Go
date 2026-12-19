// Package avatar 负责平台用户默认头像生成、纯公网 MinIO 地址写入以及历史拼接头像地址的无损兼容解析。
package avatar

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/fileurl"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/storage"
)

const (
	defaultAvatarSize = 64
	minioEnabledEnv   = "KADMIN_MINIO_ENABLED"
	minioPublicEnv    = "KADMIN_MINIO_PUBLIC_BASE"
	minioBucketEnv    = "KADMIN_MINIO_BUCKET"
	minioEndpointEnv  = "KADMIN_MINIO_ENDPOINT"
	minioInternalEnv  = "KADMIN_MINIO_INTERNAL_ENDPOINT"
	minioAccessKeyEnv = "KADMIN_MINIO_ACCESS_KEY"
	minioSecretKeyEnv = "KADMIN_MINIO_SECRET_KEY"
	minioUseSSLEnv    = "KADMIN_MINIO_USE_SSL"
	minioRegionEnv    = "KADMIN_MINIO_REGION"
)

var defaultPalette = []color.RGBA{
	{R: 59, G: 130, B: 246, A: 255}, // 蓝色
	{R: 16, G: 185, B: 129, A: 255}, // 翠绿
	{R: 245, G: 158, B: 11, A: 255}, // 琥珀
	{R: 139, G: 92, B: 246, A: 255}, // 紫罗兰
	{R: 236, G: 72, B: 153, A: 255}, // 玫粉
	{R: 20, G: 184, B: 166, A: 255}, // 青绿
	{R: 99, G: 102, B: 241, A: 255}, // 靛蓝
	{R: 249, G: 115, B: 22, A: 255}, // 活力橙
}

// ObjectPutter 将默认头像字节流上传至 MinIO 并返回纯公网 URL；单测可替换该钩子以隔离真实网络 I/O。
type ObjectPutter func(ctx context.Context, objectKey string, body []byte, contentType string) (string, error)

// ObjectDeleter 在后续数据库写入失败时清理刚上传的孤儿头像对象；单测可替换该钩子。
type ObjectDeleter func(ctx context.Context, objectKey string) error

// PutDefaultObject 为 ProvisionDefault 使用的默认头像上传实现。
var PutDefaultObject ObjectPutter = putMinioAvatarObject

// DeleteDefaultObject 为建号写库失败时回收孤儿默认头像的清理实现。
var DeleteDefaultObject ObjectDeleter = deleteMinioAvatarObject

// IsBlank 判断传入的头像字段是否等价于“未提供头像”。
func IsBlank(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, "null")
}

// RenderDefaultPNG 仅依赖 Go 标准库生成确定性的 64x64 纯色背景加人物剪影 PNG 默认头像（零第三方依赖）。
func RenderDefaultPNG(seed string) ([]byte, error) {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(seed))))
	bg := defaultPalette[int(sum[0])%len(defaultPalette)]
	fg := color.RGBA{R: 255, G: 255, B: 255, A: 235}

	img := image.NewRGBA(image.Rect(0, 0, defaultAvatarSize, defaultAvatarSize))
	const cx = defaultAvatarSize / 2
	for y := 0; y < defaultAvatarSize; y++ {
		for x := 0; x < defaultAvatarSize; x++ {
			// 头部圆心位于 (32, 23)，半径 10。
			dxHead := float64(x) + 0.5 - float64(cx)
			dyHead := float64(y) + 0.5 - 23.0
			inHead := dxHead*dxHead+dyHead*dyHead <= 10.0*10.0

			// 肩部椭圆中心位于 (32, 54)，长短轴 rx=19、ry=15，裁剪 y >= 37 区域。
			dxBody := (float64(x) + 0.5 - float64(cx)) / 19.0
			dyBody := (float64(y) + 0.5 - 54.0) / 15.0
			inBody := y >= 37 && dxBody*dxBody+dyBody*dyBody <= 1.0

			if inHead || inBody {
				img.SetRGBA(x, y, fg)
			} else {
				img.SetRGBA(x, y, bg)
			}
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ProvisionDefault 为指定用户名生成默认 PNG 头像并上传至 MinIO，返回纯公网 MinIO URL；
// 若对象存储未启用或上传失败，仅记录日志并返回 ("", warning)，确保绝不阻断注册与建号流程。
func ProvisionDefault(ctx context.Context, userName string) (avatarURL string, warning string) {
	url, warn, _ := ProvisionDefaultWithCleanup(ctx, userName)
	return url, warn
}

// ProvisionDefaultWithCleanup 在 ProvisionDefault 基础上额外返回幂等清理回调，
// 供调用方在后续数据库插入失败时回收已上传的孤儿头像对象。
func ProvisionDefaultWithCleanup(ctx context.Context, userName string) (avatarURL string, warning string, cleanup func()) {
	noop := func() {}
	if !envBool(minioEnabledEnv) {
		return "", "对象存储未启用，默认头像已留空", noop
	}
	body, err := RenderDefaultPNG(userName)
	if err != nil {
		log.Printf("platform avatar render failed for %q: %v", userName, err)
		return "", "默认头像生成失败，头像已留空", noop
	}
	suffix, err := randomHex(12)
	if err != nil {
		log.Printf("platform avatar random key failed for %q: %v", userName, err)
		return "", "默认头像生成失败，头像已留空", noop
	}
	objectKey := path.Join("avatars", "datum", "default", time.Now().Format("20060102"), suffix+".png")
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	pureURL, err := PutDefaultObject(ctx, objectKey, body, "image/png")
	if err != nil {
		log.Printf("platform avatar MinIO upload degraded for %q: %v", userName, err)
		return "", "默认头像上传 MinIO 失败，头像已留空", noop
	}
	cleaned := false
	cleanupFn := func() {
		if cleaned {
			return
		}
		cleaned = true
		cleanCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if delErr := DeleteDefaultObject(cleanCtx, objectKey); delErr != nil {
			log.Printf("platform avatar orphan cleanup failed for %q: %v", objectKey, delErr)
		}
	}
	if len(pureURL) > 255 {
		cleanupFn()
		log.Printf("platform avatar URL length %d exceeds 255 for %q", len(pureURL), userName)
		return "", "默认头像地址超出长度限制，头像已留空", noop
	}
	return pureURL, "", cleanupFn
}

// ResolveForRead 在读取响应阶段无损解析库内头像地址，不改写数据库原记录：
// 识别历史「本地前缀 + MinIO 地址」拼接形态、minio:// 协议以及容器内网 MinIO 地址并还原为可访问的纯 MinIO 公网地址；
// 纯本地相对路径（如 /api/uploads/... 或 /profile/upload/...）及合法签名外链保持原样可用。
func ResolveForRead(stored string) string {
	trimmed := strings.TrimSpace(stored)
	if IsBlank(trimmed) {
		return ""
	}
	if embedded, ok := fileurl.ExtractEmbeddedObjectURL(trimmed); ok {
		if rebuilt, rebuildOK := rebuildIfMinioObjectURL(embedded); rebuildOK {
			return rebuilt
		}
		if !strings.HasPrefix(strings.ToLower(embedded), "minio://") {
			return embedded
		}
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "minio://") || hasInternalMinioHost(trimmed) {
		if rebuilt, rebuildOK := rebuildPublicObjectURL(trimmed); rebuildOK {
			return rebuilt
		}
	}
	for _, prefix := range []string{"/dev-api/", "/prod-api/", "/stage-api/"} {
		if strings.HasPrefix(trimmed, prefix) {
			return "/" + strings.TrimPrefix(trimmed, prefix)
		}
	}
	return trimmed
}

// NormalizeForWrite 在写回 ptmj_user.avatar 前统一规范化头像地址：
// 将历史拼接地址、minio:// 协议或容器内网主机名收敛为纯公网 MinIO URL，其余相对路径或外链原样保留。
func NormalizeForWrite(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if IsBlank(trimmed) {
		return ""
	}
	if embedded, ok := fileurl.ExtractEmbeddedObjectURL(trimmed); ok {
		if rebuilt, rebuildOK := rebuildIfMinioObjectURL(embedded); rebuildOK {
			return rebuilt
		}
		if !strings.HasPrefix(strings.ToLower(embedded), "minio://") {
			return embedded
		}
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "minio://") || hasInternalMinioHost(trimmed) {
		if rebuilt, rebuildOK := rebuildPublicObjectURL(trimmed); rebuildOK {
			return rebuilt
		}
	}
	for _, prefix := range []string{"/dev-api/", "/prod-api/", "/stage-api/"} {
		if strings.HasPrefix(trimmed, prefix) {
			return "/" + strings.TrimPrefix(trimmed, prefix)
		}
	}
	return trimmed
}

// rebuildIfMinioObjectURL 仅在内层对象地址属于已知 MinIO 地址（minio://、内网主机、本地回环或同公网基址）且不带签名参数时重建公网 URL，
// 若内层是带签名的第三方外链则保留其原始签名 URL。
func rebuildIfMinioObjectURL(raw string) (string, bool) {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "minio://") || hasInternalMinioHost(raw) {
		return rebuildPublicObjectURL(raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if parsed.RawQuery != "" {
		return raw, true
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "127.0.0.1" || host == "localhost" {
		return rebuildPublicObjectURL(raw)
	}
	if base := publicMinioBase(); base != "" {
		if baseParsed, baseErr := url.Parse(base); baseErr == nil && strings.EqualFold(baseParsed.Host, parsed.Host) {
			return rebuildPublicObjectURL(raw)
		}
	}
	return raw, true
}

func hasInternalMinioHost(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "minio" || host == "server"
}

func rebuildPublicObjectURL(raw string) (string, bool) {
	bucket, objectKey, err := fileurl.Parse(raw)
	if err != nil {
		return "", false
	}
	base := publicMinioBase()
	if base == "" {
		return "", false
	}
	builder, err := fileurl.NewBuilder(bucket, base)
	if err != nil {
		return "", false
	}
	built, err := builder.ObjectURL(objectKey)
	if err != nil {
		return "", false
	}
	return built, true
}

func publicMinioBase() string {
	if configured := envString(minioPublicEnv, ""); configured != "" {
		return configured
	}
	// 未配置显式公网基址时拒绝偷偷拼接回环默认端口，防止把远程客户端不可达的 127.0.0.1 地址写入数据库。
	return ""
}

func newMinioStore(bucket string) *storage.Minio {
	return storage.NewMinio(storage.MinioConfig{
		Endpoints: []string{envString(minioEndpointEnv, "127.0.0.1:19000"), envString(minioInternalEnv, "minio:9000")},
		AccessKey: envString(minioAccessKeyEnv, ""),
		SecretKey: envString(minioSecretKeyEnv, ""),
		Bucket:    bucket,
		UseSSL:    envBool(minioUseSSLEnv),
		Region:    envString(minioRegionEnv, "us-east-1"),
		Timeout:   3 * time.Second,
	})
}

func putMinioAvatarObject(ctx context.Context, objectKey string, body []byte, contentType string) (string, error) {
	bucket := envString(minioBucketEnv, "kadmin")
	base := publicMinioBase()
	if base == "" {
		return "", fmt.Errorf("public MinIO base URL is not configured")
	}
	builder, err := fileurl.NewBuilder(bucket, base)
	if err != nil {
		return "", err
	}
	pureURL, err := builder.ObjectURL(objectKey)
	if err != nil {
		return "", err
	}
	if err := newMinioStore(bucket).Put(ctx, objectKey, bytes.NewReader(body), int64(len(body)), contentType); err != nil {
		return "", fmt.Errorf("minio put %s: %w", objectKey, err)
	}
	return pureURL, nil
}

func deleteMinioAvatarObject(ctx context.Context, objectKey string) error {
	bucket := envString(minioBucketEnv, "kadmin")
	return newMinioStore(bucket).Delete(ctx, objectKey)
}

func randomHex(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func envString(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "t", "yes", "y", "on":
		return true
	default:
		return false
	}
}
