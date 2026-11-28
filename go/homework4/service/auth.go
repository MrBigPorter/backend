package service

import (
	"blog/models"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type AuthService struct {
	db        *gorm.DB
	jwtSecret string
}

func NewAuthService(db *gorm.DB, jwtSecret string) *AuthService {
	return &AuthService{db: db, jwtSecret: jwtSecret}
}

func (s *AuthService) Register(username, email, password string) (*models.User, error) {
	//归一化
	username, email = normalize(username, email)
	//校验用户名、邮箱、密码
	if err := validateRegisterInput(username, email, password); err != nil {
		return nil, err
	}
	//查重
	var existing models.User
	err := s.db.Where("username = ? OR email = ?", username, email).First(&existing).Error

	var user models.User

	switch {
	case err == nil:
		if existing.Username == username {
			return nil, ErrUsernameTaken
		}
		return nil, ErrEmailTaken
	case errors.Is(err, gorm.ErrRecordNotFound):
		//生成密码
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}

		//建用户并插入
		user = models.User{Username: username, Email: email, Password: string(hash)}
		if err := s.db.Create(&user).Error; err != nil {
			//并发注册时，会拿到唯一约束错误
			return nil, mapUniqueViolation(err)
		}
	default:
		return nil, err
	}
	return &user, nil
}

// mapUniqueViolation 把 PostgreSQL 的唯一约束冲突（23505）翻译成业务错误。
// 约束名里带 username/email 就映射成对应哨兵错误；
// 其他约束或不是 23505 的错误原样返回，交给上层记日志返回 500。
func mapUniqueViolation(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if strings.Contains(pgErr.ConstraintName, "username") {
			return ErrUsernameTaken
		}
		if strings.Contains(pgErr.ConstraintName, "email") {
			return ErrEmailTaken
		}
	}
	return err
}
