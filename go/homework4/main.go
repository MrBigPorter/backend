package main

import (
	"blog/config"
	"blog/db"
	"blog/models"
	"log"
)

func main() {
	//1.读配置（数据库地址、端口、JWT 密钥）
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	//2.连库
	dbConn, err := db.New(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("连库数据库失败: %v", err)
	}

	if err := dbConn.AutoMigrate(&models.User{}, &models.Post{}); err != nil {
		log.Fatalf("auto migrate: %v", err)
	}

}
