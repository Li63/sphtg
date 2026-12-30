package articleshortvideo

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func workbenchTestService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	return NewService(db), mock
}

func TestWorkbenchListScopesReadyVideoScriptsToGenerator(t *testing.T) {
	svc, mock := workbenchTestService(t)
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM article_short_video_scripts AS s JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL WHERE .*s.tenant_id = \\? AND s.generated_by = \\? AND s.status = \\? AND s.content_type = \\?.*a.title LIKE \\?").
		WithArgs(int64(7), int64(8), StatusReady, "short_video", "%标题%").
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(1))
	now := time.Now()
	mock.ExpectQuery("SELECT s.article_id, a.title AS article_title, s.title, s.updated_at FROM article_short_video_scripts AS s JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL WHERE .*s.tenant_id = \\? AND s.generated_by = \\? AND s.status = \\? AND s.content_type = \\?.*a.title LIKE \\? ORDER BY s.updated_at DESC, s.article_id DESC LIMIT \\?").
		WithArgs(int64(7), int64(8), StatusReady, "short_video", "%标题%", 20).
		WillReturnRows(sqlmock.NewRows([]string{"article_id", "article_title", "title", "updated_at"}).AddRow(12, "文章标题", "转换标题", now))
	rows, total, err := svc.ListForWorkbench(7, 8, "标题", 1, 20)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].ArticleID != 12 {
		t.Fatalf("rows=%+v total=%d err=%v", rows, total, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkbenchGetDoesNotReturnUnavailableScript(t *testing.T) {
	svc, mock := workbenchTestService(t)
	mock.ExpectQuery("SELECT s.article_id, a.title AS article_title, s.title, s.tags, s.description, s.body, s.updated_at FROM article_short_video_scripts AS s JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL WHERE s.tenant_id = \\? AND s.generated_by = \\? AND s.article_id = \\? AND s.status = \\? AND s.content_type = \\? LIMIT \\?").
		WithArgs(int64(7), int64(8), int64(12), StatusReady, "short_video", 1).
		WillReturnRows(sqlmock.NewRows([]string{"article_id", "article_title"}))
	_, err := svc.GetForWorkbench(7, 8, 12)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkbenchGetReturnsEditableCopyFields(t *testing.T) {
	svc, mock := workbenchTestService(t)
	now := time.Now()
	mock.ExpectQuery("SELECT s.article_id, a.title AS article_title, s.title, s.tags, s.description, s.body, s.updated_at FROM article_short_video_scripts AS s JOIN articles AS a ON a.id = s.article_id AND a.tenant_id = s.tenant_id AND a.deleted_at IS NULL WHERE s.tenant_id = \\? AND s.generated_by = \\? AND s.article_id = \\? AND s.status = \\? AND s.content_type = \\? LIMIT \\?").
		WithArgs(int64(7), int64(8), int64(12), StatusReady, "short_video", 1).
		WillReturnRows(sqlmock.NewRows([]string{"article_id", "article_title", "title", "tags", "description", "body", "updated_at"}).
			AddRow(12, "文章标题", "视频标题", []byte(`["#品牌"]`), "发布描述", "口播正文", now))
	row, err := svc.GetForWorkbench(7, 8, 12)
	if err != nil || row.ArticleID != 12 || row.ArticleTitle != "文章标题" || row.Title != "视频标题" || row.Body != "口播正文" || string(row.Tags) != `["#品牌"]` {
		t.Fatalf("row=%+v err=%v", row, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestStatusesExposeConversionTypeForArticleAction(t *testing.T) {
	svc, mock := workbenchTestService(t)
	mock.ExpectQuery("SELECT article_id, status, template_key, content_type FROM `article_short_video_scripts` WHERE tenant_id = \\? AND article_id IN \\(\\?\\)").
		WithArgs(int64(7), int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"article_id", "status", "template_key", "content_type"}).
			AddRow(12, StatusReady, "short_video_qa", "short_video"))
	statuses, err := svc.Statuses(7, []int64{12})
	if err != nil || statuses[12].ContentType != "short_video" {
		t.Fatalf("statuses=%+v err=%v", statuses, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
