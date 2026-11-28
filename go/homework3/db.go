package main

import (
	"log"
	"os"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func InitDB() *gorm.DB {

	os.Remove("blog.db") // 开发期:每次启动全新数据库

	// 创建数据库，无则自动创建
	db, err := gorm.Open(sqlite.Open("blog.db"), &gorm.Config{})

	if err != nil {
		log.Fatal("连接数据库失败: ", err)
	}

	//创建表结构，有自动补新增
	if err := db.AutoMigrate(&User{}, &Post{}, &Comment{}); err != nil {
		log.Fatal("创建表失败", err)
	}

	log.Println("创建表完成")

	return db
}
