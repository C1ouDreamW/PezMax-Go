package studysync

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUnixPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode bits are not enforced on Windows")
	}
	env := newTestEnv(t)
	// Exercise every file class: memory json/md, session json, artifact bin/json.
	courses, prefs := sampleCourseAndPrefs()
	status, raw, _ := env.jsonRequest(http.MethodPut, "/v1/study/memory", tokenAlice, memoryPayload(0, "权限测试", courses, prefs))
	if status != http.StatusOK {
		t.Fatalf("memory put status=%d body=%s", status, raw)
	}
	status, raw, _ = env.uploadArtifact(tokenAlice, "f.txt", "权限附件", []byte("perm content"))
	if status != http.StatusCreated {
		t.Fatalf("artifact upload status=%d body=%s", status, raw)
	}
	artifact := decodeInto[ArtifactMetadata](t, raw)
	session := env.createSession(tokenAlice, "权限会话")
	_, turn, _ := env.createTurn(tokenAlice, session.ID, "req-perm-0001", validDeviceA(), "权限问题")
	status, _ = env.startTurn(tokenAlice, session.ID, turn.Turn.ID, validDeviceA(), turn.Turn.Generation)
	if status != http.StatusOK {
		t.Fatalf("start status=%d", status)
	}
	status, raw = env.finishTurn(tokenAlice, session.ID, turn.Turn.ID, validDeviceA(), turn.Turn.Generation, "completed",
		map[string]any{"text": "权限回答", "attachments": []string{artifact.ID}})
	if status != http.StatusOK {
		t.Fatalf("finish status=%d body=%s", status, raw)
	}

	seenFiles := 0
	seenDirs := 0
	err := filepath.Walk(env.dir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		mode := info.Mode().Perm()
		if info.IsDir() {
			seenDirs++
			if mode != 0o700 {
				t.Errorf("dir %s mode=%o want 0700", path, mode)
			}
			return nil
		}
		seenFiles++
		if mode != 0o600 {
			t.Errorf("file %s mode=%o want 0600", path, mode)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk data dir: %v", err)
	}
	if seenDirs < 5 || seenFiles < 5 {
		t.Fatalf("expected user/sessions/artifacts dirs and memory/session/artifact files, dirs=%d files=%d", seenDirs, seenFiles)
	}
}
