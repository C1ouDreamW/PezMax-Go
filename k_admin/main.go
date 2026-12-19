package main

//go:generate go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g main.go -d . --parseInternal -o internal/kadmin/docs --outputTypes go,json,yaml

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	// ① 引入框架适配器（自注册）
	_ "github.com/GoAdminGroup/go-admin/adapter/gin"
	// ② 引入数据库驱动（PostgreSQL）
	_ "github.com/GoAdminGroup/go-admin/modules/db/drivers/postgres"
	// ③ 引入主题（必须！否则 panic: wrong theme name）
	_ "github.com/GoAdminGroup/themes/adminlte"

	"github.com/GoAdminGroup/go-admin/engine"
	"github.com/GoAdminGroup/go-admin/internal/kadmin"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/convert"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/fileurl"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/secrets"
	"github.com/GoAdminGroup/go-admin/modules/config"
	"github.com/GoAdminGroup/go-admin/modules/language"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

func main() {
	if err := run(); err != nil {
		log.Printf("KAdmin 后端服务启动失败：%v", err)
		os.Exit(1)
	}
}

// @title KAdmin API
// @version 1.0
// @description KAdmin 前后端分离接口文档。除登录、刷新令牌和公开配置外，请使用 Bearer Token 调用接口。
// @license.name Apache 2.0
// @license.url https://www.apache.org/licenses/LICENSE-2.0.html
// @BasePath /api
// @schemes http https
// @accept json
// @produce json
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
func run() error {
	if err := loadEnvironment(".env"); err != nil {
		return fmt.Errorf("加载根目录 .env 失败: %w", err)
	}
	if err := validateCredentials(); err != nil {
		return err
	}

	debug := getenvBool("KADMIN_APP_DEBUG", false)
	// Swagger 默认停用（接口文档不对外暴露），需要时显式 KADMIN_SWAGGER_ENABLED=true 开启。
	swaggerEnabled := getenvBool("KADMIN_SWAGGER_ENABLED", false)
	if debug {
		gin.SetMode(gin.DebugMode)
	} else {
		gin.SetMode(gin.ReleaseMode)
	}
	gin.DefaultWriter = io.Discard
	log.SetOutput(ginDebugErrorWriter{destination: os.Stderr})

	r := gin.New()
	// 出站 QoS 最外层：bulk（试卷/电子书下载、头像/封面）共享 80% 上行桶，
	// 其余小响应直通；计量压缩后的线上字节，详见 internal/kadmin/qos.go。
	qosEnabled, qosDesc := kadmin.SetupEgressQoS(debug)
	r.Use(kadmin.EgressQoSMiddleware())
	// 出站压缩在 QoS 之内挂载，go-admin 控制台资源、Swagger 与 JSON API 一并
	// 生效；详见 internal/kadmin/gzip.go。
	r.Use(kadmin.GzipMiddleware())
	e := engine.Default()
	addr := net.JoinHostPort(getenv("KADMIN_APP_HOST", "127.0.0.1"), getenv("KADMIN_APP_PORT", "9033"))

	// ③ 配置
	cfg := config.Config{
		Env: config.EnvLocal,
		Databases: config.DatabaseList{
			"default": {
				Host:            getenv("KADMIN_DB_HOST", "127.0.0.1"),
				Port:            getenv("KADMIN_DB_PORT", "15432"),
				User:            getenv("KADMIN_DB_USER", "postgres"),
				Pwd:             os.Getenv("KADMIN_DB_PASSWORD"),
				Name:            getenv("KADMIN_DB_NAME", "kadmin"),
				Driver:          config.DriverPostgresql,
				MaxIdleConns:    50,
				MaxOpenConns:    150,
				ConnMaxLifetime: time.Hour,
			},
		},
		UrlPrefix: "admin", // 所有后台路由在 /admin/ 下
		Store:     config.Store{Path: "./uploads", Prefix: "uploads"},
		Extra: config.ExtraInfo{
			"minio": minioConfig(),
		},
		Language: language.CN, // 中文
		Debug:    debug,
	}

	// ④ 初始化引擎
	requestLogs, appRuntime, err := setupBackend(r, e, &cfg)
	if err != nil {
		return err
	}
	probeDatumInfra()
	defer closeDatabase(e)
	defer requestLogs.Close()
	defer appRuntime.Close()
	kadmin.RegisterSwagger(r, swaggerEnabled)

	// 访问根路径自动跳转到后台
	r.GET("/", func(c *gin.Context) {
		c.Redirect(302, "/admin")
	})

	// uploads 目录的对象键均为写入后不变的 UUID/哈希命名，可安全长缓存：
	// 命中浏览器缓存的二次访问不再消耗上行带宽。静态路由只服务具体文件，
	// 目录请求（/uploads/）返回 404，避免暴露本地目录列表。
	kadmin.RegisterUploadsStatic(r, "./uploads", immutableUploadsCache)

	listener, err := listenHTTP(addr)
	if err != nil {
		return err
	}

	server := &http.Server{
		Handler: r,
		// 慢连接防护只限“建连+请求头”与空闲窗口。刻意不设 Read/WriteTimeout：
		// 上行受限主机上大文件上传/下载的长传输会被整体超时误杀，带宽调度
		// 交给边缘反代（deploy/nginx.conf.template）与后续的出口 QoS。
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- server.Serve(listener)
	}()

	mode := gin.ReleaseMode
	if debug {
		mode = gin.DebugMode
	}
	log.Printf("KAdmin 后端服务启动成功（模式：%s）", mode)
	log.Printf("HTTP 监听地址：%s", listener.Addr())
	if qosEnabled {
		log.Printf("出站 QoS 已启用：%s", qosDesc)
	} else {
		log.Printf("出站 QoS 未启用：%s", qosDesc)
	}
	log.Print("KAdmin API 前缀：/api；前端项目：admin-web（独立运行）")
	if swaggerEnabled {
		log.Print("Swagger API 文档：/swagger/index.html")
	} else {
		log.Print("Swagger API 文档已停用（设置 KADMIN_SWAGGER_ENABLED=true 开启）")
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(quit)

	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("HTTP 服务异常退出: %w", err)
		}
		return nil
	case sig := <-quit:
		log.Printf("收到退出信号 %s，正在停止 KAdmin 后端服务", sig)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return fmt.Errorf("HTTP 服务停止失败: %w", err)
	}

	if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("HTTP 服务停止时发生错误: %w", err)
	}
	log.Print("KAdmin 后端服务已停止")
	return nil
}

func setupBackend(r *gin.Engine, e *engine.Engine, cfg *config.Config) (requestLogs *kadmin.RequestLogListener, appRuntime *kadmin.Runtime, err error) {
	stage := "初始化 GoAdmin 公共组件"
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%s失败: %v", stage, recovered)
		}
		if err != nil && requestLogs != nil {
			requestLogs.Close()
			requestLogs = nil
		}
		if err != nil && appRuntime != nil {
			appRuntime.Close()
			appRuntime = nil
		}
	}()

	e.AddConfig(cfg)
	requestLogs = kadmin.NewRequestLogListener(e.DefaultConnection())
	r.Use(requestLogs.Middleware())
	if err := e.Use(r); err != nil {
		return nil, nil, fmt.Errorf("%s失败: %w", stage, err)
	}

	stage = "注册 KAdmin API"
	appRuntime, err = kadmin.Register(r, e.DefaultConnection())
	if err != nil {
		return nil, nil, fmt.Errorf("%s失败: %w", stage, err)
	}
	// Feed the request log listener into the interface load ranking sampler so
	// every logged request is aggregated into the bounded metric buckets.
	requestLogs.AttachMetricSink(appRuntime.LoadRankSampler())
	return requestLogs, appRuntime, nil
}

func listenHTTP(addr string) (net.Listener, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("HTTP 服务监听 %q 失败: %w", addr, err)
	}
	return listener, nil
}

func immutableUploadsCache(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	// These PDFs are already public static resources. Permit credential-free
	// reads by the desktop's local PDF worker, including its file:// origin.
	if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) &&
		strings.HasSuffix(strings.ToLower(c.Request.URL.Path), ".pdf") && c.GetHeader("Origin") != "" {
		c.Header("Access-Control-Allow-Origin", "*")
	}
	c.Next()
}

type ginDebugErrorWriter struct {
	destination io.Writer
}

func (w ginDebugErrorWriter) Write(p []byte) (int, error) {
	message := bytes.TrimLeft(p, "\r\n")
	if bytes.HasPrefix(message, []byte("[GIN-debug]")) &&
		!bytes.HasPrefix(message, []byte("[GIN-debug] [ERROR]")) {
		return len(p), nil
	}
	return w.destination.Write(p)
}

func closeDatabase(e *engine.Engine) {
	for _, err := range e.PostgresqlConnection().Close() {
		if err != nil {
			log.Printf("关闭数据库连接失败：%v", err)
		}
	}
}

func loadEnvironment(path string) error {
	if err := godotenv.Load(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func getenv(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func getenvBool(key string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch value {
	case "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	case "":
		return fallback
	default:
		return fallback
	}
}

func validateCredentials() error {
	for _, key := range []string{"KADMIN_DB_PASSWORD", "KADMIN_REDIS_PASSWORD"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return fmt.Errorf("必须配置 %s", key)
		}
	}
	if len(os.Getenv("KADMIN_JWT_SECRET")) < 32 {
		return errors.New("KADMIN_JWT_SECRET 必须至少 32 字节")
	}
	if getenvBool("KADMIN_MINIO_ENABLED", false) {
		for _, key := range []string{"KADMIN_MINIO_ACCESS_KEY", "KADMIN_MINIO_SECRET_KEY"} {
			if strings.TrimSpace(os.Getenv(key)) == "" {
				return fmt.Errorf("启用 MinIO 时必须配置 %s", key)
			}
		}
	}
	if err := secrets.ValidateEnv(); err != nil {
		return fmt.Errorf("密保加密密钥配置无效: %w", err)
	}
	return nil
}

func minioConfig() map[string]interface{} {
	return map[string]interface{}{
		"enabled":           getenvBool("KADMIN_MINIO_ENABLED", false),
		"endpoint":          getenv("KADMIN_MINIO_ENDPOINT", "127.0.0.1:19000"),
		"internal_endpoint": getenv("KADMIN_MINIO_INTERNAL_ENDPOINT", "minio:9000"),
		"access_key":        os.Getenv("KADMIN_MINIO_ACCESS_KEY"),
		"secret_key":        os.Getenv("KADMIN_MINIO_SECRET_KEY"),
		"bucket":            getenv("KADMIN_MINIO_BUCKET", "kadmin"),
		"use_ssl":           getenvBool("KADMIN_MINIO_USE_SSL", false),
	}
}

// probeDatumInfra 预检 datum 模块依赖的基础组件（LibreOffice 转档、文件 URL 重写），
// 在启动日志中暴露配置问题；组件不可用不阻断启动，转档上传时按原逻辑报错。
func probeDatumInfra() {
	converterConfig := convert.ConfigFromEnv(getenv)
	converter := convert.New(converterConfig)
	probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := converter.Probe(probeCtx); err != nil {
		log.Printf("LibreOffice 转档器不可用（转档上传将按原逻辑报错）：%v", err)
	} else {
		log.Printf("LibreOffice 转档器就绪（%s，并发 %d，单次超时 %s）",
			converterConfig.Bin, converterConfig.MaxConcurrent, converterConfig.Timeout)
	}

	if _, err := secrets.FromEnv(); err != nil {
		log.Printf("密保问题加密未启用（未注入 %s，当前降级为明文兼容模式；生产建议配置密钥并设 %s=true）", secrets.PrimaryKeyEnv, secrets.RequiredEnv)
	} else {
		log.Printf("密保问题 AES-256-GCM 加密已就绪（环境变量 %s）", secrets.PrimaryKeyEnv)
	}

	rewriter, err := fileurl.FromEnv(getenv)
	if err != nil {
		log.Printf("文件 URL 重写器未启用：%v", err)
		return
	}
	log.Printf("文件 URL 重写器就绪（%s）", rewriter.Describe())
}
