package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"blog/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const adminPendingPath = "/api/v1/admin/comments/pending"

// registerAdmin 注册并直接提权；RequireAuth 每次请求都从数据库读 role，
// 所以同一个 token 立刻按 admin 处理。
func registerAdmin(t *testing.T, engine *gin.Engine, conn *gorm.DB, username string) (string, uint) {
	t.Helper()

	token, id := registerAndLogin(t, engine, username)
	if err := conn.Model(&models.User{}).Where("id = ?", id).
		Update("role", models.RoleAdmin).Error; err != nil {
		t.Fatalf("提权失败: %v", err)
	}
	return token, id
}

func reviewPath(id any) string {
	return fmt.Sprintf("/api/v1/admin/comments/%v/status", id)
}

type adminQueueEnvelope struct {
	Items      []commentBody `json:"items"`
	Page       int           `json:"page"`
	Size       int           `json:"size"`
	Total      int64         `json:"total"`
	TotalPages int           `json:"total_pages"`
	HasNext    bool          `json:"has_next"`
}

func getAdminQueue(t *testing.T, engine *gin.Engine, path, token string) adminQueueEnvelope {
	t.Helper()

	rec := sendJSON(t, engine, http.MethodGet, path, "", token)
	resp := assertStatus(t, rec, http.StatusOK, 0)
	var env adminQueueEnvelope
	if err := json.Unmarshal(resp.Data, &env); err != nil {
		t.Fatalf("解析审核队列失败: %v", err)
	}
	return env
}

// 6.3 + 6.4：admin 路由只对管理员开放；未登录 401 先于 403。
func TestAdminCommentRoutesRequireAdmin(t *testing.T) {
	engine, _ := newTestEngine(t)
	userToken, _ := registerAndLogin(t, engine, "alice")

	// 未登录。
	assertStatus(t, sendJSON(t, engine, http.MethodGet, adminPendingPath, "", ""), http.StatusUnauthorized, 40100)
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(999999), `{"status":"approved"}`, ""), http.StatusUnauthorized, 40100)

	// 普通用户：即使目标是确定不存在的评论，也必须在鉴权层被挡成 403。
	assertStatus(t, sendJSON(t, engine, http.MethodGet, adminPendingPath, "", userToken), http.StatusForbidden, 40300)
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(999999), `{"status":"approved"}`, userToken), http.StatusForbidden, 40300)
}

// 9.1：普通用户对已存在的评论同样是 403，且审核状态不能被越权修改。
func TestAdminCommentRoutesForbiddenOnExistingComment(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	adminToken, _ := registerAdmin(t, engine, conn, "admin")

	post := createPostByToken(t, engine, aliceToken, "文章", "正文")
	comment := createCommentByToken(t, engine, aliceToken, post.ID, "待审核评论")

	// 队列和审核都在鉴权层拒绝，目标评论存在也一样。
	assertStatus(t, sendJSON(t, engine, http.MethodGet, adminPendingPath, "", bobToken),
		http.StatusForbidden, 40300)
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID),
		`{"status":"approved"}`, bobToken), http.StatusForbidden, 40300)

	// 评论仍是 pending，管理员队列能看到它。
	queue := getAdminQueue(t, engine, adminPendingPath, adminToken)
	var found bool
	for _, item := range queue.Items {
		if item.ID == comment.ID {
			found = true
			if item.Status != models.CommentStatusPending {
				t.Fatalf("越权后评论状态 = %q，期望 pending", item.Status)
			}
		}
	}
	if !found {
		t.Fatalf("待审核队列缺少评论 %d: %+v", comment.ID, queue.Items)
	}
}

// 9.2：并发 approve/reject 混合，走真实 router。20 goroutine × 50 轮，
// 每轮只有一个 200，其余 409；终态等于赢家提交的状态且不能再互转。
func TestAdminCommentReviewConcurrentMixed(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	adminToken, _ := registerAdmin(t, engine, conn, "admin")
	post := createPostByToken(t, engine, aliceToken, "并发审核", "正文")

	const workers = 20
	const rounds = 50

	for round := 0; round < rounds; round++ {
		comment := createCommentByToken(t, engine, aliceToken, post.ID, fmt.Sprintf("混合第 %d 轮", round))

		var (
			wg       sync.WaitGroup
			start    = make(chan struct{})
			codes    = make([]int, workers)
			statuses = make([]string, workers)
		)
		for i := 0; i < workers; i++ {
			statuses[i] = models.CommentStatusApproved
			if i%2 == 1 {
				statuses[i] = models.CommentStatusRejected
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				body := fmt.Sprintf(`{"status":%q}`, statuses[i])
				codes[i] = sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), body, adminToken).Code
			}(i)
		}
		close(start)
		wg.Wait()

		ok, conflict, winner := 0, 0, -1
		for i, code := range codes {
			switch code {
			case http.StatusOK:
				ok++
				winner = i
			case http.StatusConflict:
				conflict++
			default:
				t.Errorf("第 %d 轮 goroutine %d 状态码 = %d, 期望 200 或 409", round, i, code)
			}
		}
		if ok != 1 || conflict != workers-1 {
			t.Fatalf("第 %d 轮 200=%d 409=%d, 期望 1/%d", round, ok, conflict, workers-1)
		}

		var stored models.Comment
		if err := conn.First(&stored, comment.ID).Error; err != nil {
			t.Fatalf("第 %d 轮读取评论失败: %v", round, err)
		}
		if stored.Status != statuses[winner] {
			t.Fatalf("第 %d 轮终态 = %q, 期望赢家提交的 %q", round, stored.Status, statuses[winner])
		}

		other := models.CommentStatusApproved
		if statuses[winner] == models.CommentStatusApproved {
			other = models.CommentStatusRejected
		}
		rec := sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID),
			fmt.Sprintf(`{"status":%q}`, other), adminToken)
		assertStatus(t, rec, http.StatusConflict, 40900)

		var after models.Comment
		if err := conn.First(&after, comment.ID).Error; err != nil {
			t.Fatalf("第 %d 轮二次读取评论失败: %v", round, err)
		}
		if after.Status != stored.Status {
			t.Fatalf("第 %d 轮终态被改写: %q -> %q", round, stored.Status, after.Status)
		}
	}
}

// 6.3：待审核队列只含 pending、评论未软删、文章未软删；分页与六字段信封。
func TestAdminCommentQueue(t *testing.T) {
	engine, conn := newTestEngine(t)
	adminToken, adminID := registerAdmin(t, engine, conn, "admin")
	post := createPostByToken(t, engine, adminToken, "文章", "正文")

	first := createCommentByToken(t, engine, adminToken, post.ID, "第一条")
	second := createCommentByToken(t, engine, adminToken, post.ID, "第二条")
	third := createCommentByToken(t, engine, adminToken, post.ID, "第三条")

	// 非 pending 与软删评论不入队。
	approved := models.Comment{PostID: post.ID, UserID: adminID, Content: "已通过", Status: models.CommentStatusApproved}
	rejected := models.Comment{PostID: post.ID, UserID: adminID, Content: "已拒绝", Status: models.CommentStatusRejected}
	if err := conn.Create(&approved).Error; err != nil {
		t.Fatalf("插入 approved 失败: %v", err)
	}
	if err := conn.Create(&rejected).Error; err != nil {
		t.Fatalf("插入 rejected 失败: %v", err)
	}
	deleted := createCommentByToken(t, engine, adminToken, post.ID, "被删除")
	if err := conn.Delete(&models.Comment{}, deleted.ID).Error; err != nil {
		t.Fatalf("软删评论失败: %v", err)
	}

	// 文章被软删后，其下 pending 评论也不入队。
	gonePost := createPostByToken(t, engine, adminToken, "将删除", "正文")
	createCommentByToken(t, engine, adminToken, gonePost.ID, "文章已删")
	if err := conn.Delete(&models.Post{}, gonePost.ID).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	env := getAdminQueue(t, engine, adminPendingPath+"?page=1&size=2", adminToken)
	if env.Total != 3 || len(env.Items) != 2 || !env.HasNext || env.TotalPages != 2 {
		t.Fatalf("第一页 total=%d len=%d has_next=%v total_pages=%d，期望 3/2/true/2",
			env.Total, len(env.Items), env.HasNext, env.TotalPages)
	}
	if env.Items[0].ID != first.ID || env.Items[1].ID != second.ID {
		t.Fatalf("排序错误: %d, %d（期望按 created_at, id 升序 %d, %d）",
			env.Items[0].ID, env.Items[1].ID, first.ID, second.ID)
	}
	if env.Items[0].Status != models.CommentStatusPending {
		t.Fatalf("队列 status = %q, 期望 pending", env.Items[0].Status)
	}

	env = getAdminQueue(t, engine, adminPendingPath+"?page=2&size=2", adminToken)
	if len(env.Items) != 1 || env.Items[0].ID != third.ID || env.HasNext {
		t.Fatalf("第二页不对: %+v（期望只有第三条 %d）", env.Items, third.ID)
	}

	// 每项九字段，不含 deleted_at 等内部字段。
	rec := sendJSON(t, engine, http.MethodGet, adminPendingPath, "", adminToken)
	resp := assertStatus(t, rec, http.StatusOK, 0)
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(resp.Data, &raw); err != nil {
		t.Fatalf("解析原始 items 失败: %v", err)
	}
	for i, item := range raw.Items {
		if len(item) != 9 {
			t.Fatalf("第 %d 项字段数 = %d, want 9: %v", i, len(item), item)
		}
		for _, k := range []string{"deleted_at", "email", "role", "avatar_file_id", "password"} {
			if _, ok := item[k]; ok {
				t.Fatalf("第 %d 项泄露了内部字段 %q: %v", i, k, item)
			}
		}
	}

	// 非法分页参数：400，不查库。
	assertStatus(t, sendJSON(t, engine, http.MethodGet, adminPendingPath+"?page=abc", "", adminToken), http.StatusBadRequest, 40000)
}

// 6.3：空队列返回 [] 与 total=0，不是 404。
func TestAdminCommentQueueEmpty(t *testing.T) {
	engine, conn := newTestEngine(t)
	adminToken, _ := registerAdmin(t, engine, conn, "admin")

	env := getAdminQueue(t, engine, adminPendingPath, adminToken)
	if env.Total != 0 || env.Items == nil || len(env.Items) != 0 {
		t.Fatalf("空队列 total=%d items=%#v，期望 0 与 []", env.Total, env.Items)
	}
}

// 6.4：审核状态机。审批通过后立即公开，拒绝永不出现在公开列表；
// 重复审核 409，终态之间互转 409，非法状态 400，不存在 404。
func TestAdminCommentReview(t *testing.T) {
	engine, conn := newTestEngine(t)
	adminToken, _ := registerAdmin(t, engine, conn, "admin")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	post := createPostByToken(t, engine, adminToken, "文章", "正文")

	comment := createCommentByToken(t, engine, bobToken, post.ID, "待审核评论")

	rec := sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), `{"status":"approved"}`, adminToken)
	resp := assertStatus(t, rec, http.StatusOK, 0)
	var reviewed commentBody
	if err := json.Unmarshal(resp.Data, &reviewed); err != nil {
		t.Fatalf("解析审核结果失败: %v", err)
	}
	if reviewed.Status != models.CommentStatusApproved {
		t.Fatalf("审核后 status = %q, 期望 approved", reviewed.Status)
	}
	assertCommentFields(t, resp.Data, models.CommentStatusApproved)

	// approved 后立即出现在公开列表。
	rec = sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	listResp := assertStatus(t, rec, http.StatusOK, 0)
	var page commentListEnvelope
	if err := json.Unmarshal(listResp.Data, &page); err != nil {
		t.Fatalf("解析公开列表失败: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != comment.ID {
		t.Fatalf("审批通过后公开列表 total=%d len=%d，期望 1（id=%d）", page.Total, len(page.Items), comment.ID)
	}

	// 重复审核、终态互转都是 409。
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), `{"status":"approved"}`, adminToken), http.StatusConflict, 40900)
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), `{"status":"rejected"}`, adminToken), http.StatusConflict, 40900)

	// 拒绝后不出现在公开列表。
	rejected := createCommentByToken(t, engine, bobToken, post.ID, "将被拒绝")
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(rejected.ID), `{"status":"rejected"}`, adminToken), http.StatusOK, 0)
	rec = sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	listResp = assertStatus(t, rec, http.StatusOK, 0)
	if err := json.Unmarshal(listResp.Data, &page); err != nil {
		t.Fatalf("解析公开列表失败: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("拒绝后公开列表 total=%d，期望仍为 1", page.Total)
	}

	// 非法状态、非法 id、不存在。
	for _, status := range []string{"pending", "archived", ""} {
		body := fmt.Sprintf(`{"status":%q}`, status)
		assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), body, adminToken), http.StatusBadRequest, 40000)
	}
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath("abc"), `{"status":"approved"}`, adminToken), http.StatusBadRequest, 40000)
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(999999), `{"status":"approved"}`, adminToken), http.StatusNotFound, 40400)

	// 文章软删后，其下 pending 评论审核 404。
	gonePost := createPostByToken(t, engine, adminToken, "将删除", "正文")
	orphan := createCommentByToken(t, engine, bobToken, gonePost.ID, "文章已删")
	if err := conn.Delete(&models.Post{}, gonePost.ID).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}
	assertStatus(t, sendJSON(t, engine, http.MethodPatch, reviewPath(orphan.ID), `{"status":"approved"}`, adminToken), http.StatusNotFound, 40400)
}
