// Command migrate-security-questions 用于将 public.ptmj_security 中存量的明文密保问题
// 或旧版本密钥加密的密文统一加密/轮换为当前主密钥（KADMIN_SECURITY_ENC_KEY）的 AES-256-GCM 密文。
// 工具本身完全幂等，支持 --dry-run 全链路解密与列宽预检，并通过原值比对（CAS）防止覆盖并发更新。
package main

import (
	"database/sql"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/platform/secrets"
	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
)

type migrationTask struct {
	id          int64
	oldQuestion string
	newQuestion string
	category    string
}

func main() {
	dryRun := flag.Bool("dry-run", false, "扫描并执行解密/重加密及列宽预检，不实际写入数据库")
	envFile := flag.String("env", ".env", "可选的环境变量文件路径")
	flag.Parse()

	_ = godotenv.Load(*envFile)
	if err := secrets.ValidateEnv(); err != nil {
		log.Fatalf("校验密保密钥环境配置失败：%v", err)
	}
	ring, err := secrets.FromEnv()
	if err != nil {
		log.Fatalf("加载密保加密密钥环失败（请先设置 %s）：%v", secrets.PrimaryKeyEnv, err)
	}

	dsn := buildPostgresDSN()
	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		log.Fatalf("连接数据库失败：%v", err)
	}
	defer conn.Close()

	colWidth, err := queryQuestionColumnMaxLen(conn)
	if err != nil {
		log.Fatalf("检查 ptmj_security.question 列宽失败：%v", err)
	}
	needWiden := colWidth > 0 && colWidth < secrets.MaxEncryptedQuestionLen
	if needWiden && !*dryRun {
		if _, alterErr := conn.Exec(`ALTER TABLE public.ptmj_security ALTER COLUMN question TYPE varchar(2048)`); alterErr != nil {
			log.Fatalf("自动扩展 ptmj_security.question 列宽至 varchar(2048) 失败：%v", alterErr)
		}
		log.Printf("已将 ptmj_security.question 列宽从 %d 扩展至 %d", colWidth, secrets.MaxEncryptedQuestionLen)
	}

	rows, err := conn.Query(`SELECT id, question FROM public.ptmj_security ORDER BY id ASC`)
	if err != nil {
		log.Fatalf("查询 ptmj_security 失败：%v", err)
	}
	defer rows.Close()

	var tasks []migrationTask
	var upToDateCount int
	var plaintextCount int
	var rotateCount int

	for rows.Next() {
		var id int64
		var q string
		if scanErr := rows.Scan(&id, &q); scanErr != nil {
			log.Fatalf("读取行失败：%v", scanErr)
		}
		if ring.IsEncryptedWithPrimary(q) {
			// 即便已是当前主密钥前缀，也在预检阶段验证认证标签完好。
			if _, decErr := ring.Decrypt(q); decErr != nil {
				log.Fatalf("记录 id=%d 带有当前主密钥标识但认证解密失败：%v", id, decErr)
			}
			upToDateCount++
			continue
		}
		category := "plaintext"
		if secrets.IsEncrypted(q) {
			category = "retired_key"
		}
		sealed, rewrapErr := ring.Rewrap(q)
		if rewrapErr != nil {
			log.Fatalf("预检重加密记录 id=%d（类型=%s）失败：%v", id, category, rewrapErr)
		}
		if len(sealed) > secrets.MaxEncryptedQuestionLen {
			log.Fatalf("记录 id=%d 加密后长度 %d 超过列宽上限 %d", id, len(sealed), secrets.MaxEncryptedQuestionLen)
		}
		if category == "plaintext" {
			plaintextCount++
		} else {
			rotateCount++
		}
		tasks = append(tasks, migrationTask{
			id:          id,
			oldQuestion: q,
			newQuestion: sealed,
			category:    category,
		})
	}
	if err := rows.Err(); err != nil {
		log.Fatalf("遍历结果集失败：%v", err)
	}

	log.Printf(
		"扫描与加密预检完成：当前主密钥密文=%d，待加密历史明文=%d，待轮换旧密钥密文=%d，列宽需扩展=%v（dry-run=%v）",
		upToDateCount, plaintextCount, rotateCount, needWiden, *dryRun,
	)
	if *dryRun || len(tasks) == 0 {
		return
	}

	var migrated int
	var skippedConcurrent int
	for _, task := range tasks {
		res, execErr := conn.Exec(
			`UPDATE public.ptmj_security SET question = $1, update_time = CURRENT_TIMESTAMP WHERE id = $2 AND question = $3`,
			task.newQuestion, task.id, task.oldQuestion,
		)
		if execErr != nil {
			log.Fatalf("更新记录 id=%d 失败：%v", task.id, execErr)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			skippedConcurrent++
			log.Printf("记录 id=%d 在扫描后发生并发变更或删除，已跳过覆盖（可重新执行完成收敛）", task.id)
			continue
		}
		migrated++
	}
	log.Printf("迁移完成：成功更新=%d，并发冲突跳过=%d", migrated, skippedConcurrent)
}

func queryQuestionColumnMaxLen(conn *sql.DB) (int, error) {
	var maxLen sql.NullInt64
	err := conn.QueryRow(
		`SELECT character_maximum_length FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'ptmj_security' AND column_name = 'question'`,
	).Scan(&maxLen)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !maxLen.Valid {
		return 0, nil
	}
	return int(maxLen.Int64), nil
}

func buildPostgresDSN() string {
	host := getenv("KADMIN_DB_HOST", "127.0.0.1")
	port := getenv("KADMIN_DB_PORT", "25432")
	user := getenv("KADMIN_DB_USER", "postgres")
	pass := os.Getenv("KADMIN_DB_PASSWORD")
	name := getenv("KADMIN_DB_NAME", "pezmax")
	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     net.JoinHostPort(host, port),
		Path:     name,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return fmt.Sprint(v)
	}
	return fallback
}
