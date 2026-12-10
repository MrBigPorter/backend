package handlers_test

import (
	"fmt"
	"net/http"
	"testing"

	"blog/models"
)

// 8.1：upload_enabled=false 时，头像绑定返回 503/50301；
// 资料读取、改昵称、解绑头像不依赖对象存储，保持可用。
func TestUpdateProfileAvatarWhenFileServiceDisabled(t *testing.T) {
	engine, _ := newTestEngineWithFilesDisabled(t)
	token, userID := registerAndLogin(t, engine, "alice")

	// 读资料：正常 200。
	rec := sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusOK, 0)
	fields := assertProfileResponse(t, rec)
	if fields["nickname"] != "alice" || fields["avatar_url"] != "" {
		t.Fatalf("关闭文件服务后资料 = %v/%v，期望 alice/空", fields["nickname"], fields["avatar_url"])
	}

	// 只改昵称：不碰对象存储，照常成功。
	rec = sendJSON(t, engine, http.MethodPut, mePath, `{"nickname":"小爱"}`, token)
	assertStatus(t, rec, http.StatusOK, 0)
	fields = assertProfileResponse(t, rec)
	if fields["nickname"] != "小爱" {
		t.Fatalf("改昵称后 nickname = %v，期望 小爱", fields["nickname"])
	}

	// 带 avatar_file_id：503/50301，且昵称没有被半截更新。
	file := models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  "incoming/alice.png",
		FinalBucket:  "blog-public",
		FinalKey:     "avatars/alice.png",
		OriginalName: "alice.png",
		ContentType:  "image/png",
		SizeBytes:    70,
	}
	if err := handlerTestDB.Create(&file).Error; err != nil {
		t.Fatalf("创建头像文件失败: %v", err)
	}
	body := fmt.Sprintf(`{"nickname":"阿爱","avatar_file_id":%d}`, file.ID)
	rec = sendJSON(t, engine, http.MethodPut, mePath, body, token)
	assertStatus(t, rec, http.StatusServiceUnavailable, 50301)

	user := mustReadUser(t, userID)
	if user.Nickname != "小爱" {
		t.Fatalf("绑定失败后 nickname = %q，期望保持 小爱", user.Nickname)
	}
	if user.AvatarFileID != nil || user.AvatarURL != nil {
		t.Fatalf("绑定失败后头像字段 = %v/%v，期望都为 nil", user.AvatarFileID, user.AvatarURL)
	}

	// 解绑头像：本来就没有，幂等 200。
	rec = sendJSON(t, engine, http.MethodDelete, mePath+"/avatar", "", token)
	assertStatus(t, rec, http.StatusOK, 0)
	fields = assertProfileResponse(t, rec)
	if fields["avatar_url"] != "" {
		t.Fatalf("解绑后 avatar_url = %v，期望空字符串", fields["avatar_url"])
	}
}
