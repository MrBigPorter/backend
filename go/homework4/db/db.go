package db

import (
	"fmt"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func New(databaseURL string) (*gorm.DB, error) {
	conn, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{})
	if err != nil {
		//fmt.Errorf 按格式拼字符串，然后包装成 error 返回
		return nil, fmt.Errorf("connect db: %w", err)
	}
	return conn, nil
}
