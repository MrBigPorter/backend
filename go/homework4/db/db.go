package db

import (
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func New(databaseURL string) (*gorm.DB, error) {
	gormLog := gormlogger.New(
		log.New(os.Stdout, "", log.LstdFlags),
		gormlogger.Config{
			SlowThreshold:             200 * time.Millisecond, // 超过 200ms 记慢查询
			LogLevel:                  gormlogger.Info,        // 记住所有 SQL（参数仍为 ?），本地开发用；生产调回 Warn
			IgnoreRecordNotFoundError: true,                   // 查重时 First 找不到属正常流程，不报红
			ParameterizedQueries:      true,
		},
	)
	conn, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: gormLog})
	if err != nil {
		//fmt.Errorf 按格式拼字符串，然后包装成 error 返回
		return nil, fmt.Errorf("connect db: %w", err)
	}
	return conn, nil
}
