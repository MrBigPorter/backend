package main

import (
	"fmt"
	"log"
	"os"
	"strconv"

	"blog/config"
	"blog/migrations"
)

// 用法：
//
//	go run ./cmd/migrate up
//	go run ./cmd/migrate down [n]      // 默认 1 步
//	go run ./cmd/migrate version
//	go run ./cmd/migrate force <v>
func main() {
	if len(os.Args) < 2 {
		usage()
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	dsn := cfg.DatabaseURL

	switch os.Args[1] {
	case "up":
		err = migrations.Up(dsn)
	case "down":
		n := 1
		if len(os.Args) >= 3 {
			n, err = strconv.Atoi(os.Args[2])
			if err != nil {
				log.Fatalf("down 步数必须是整数: %v", err)
			}
		}
		err = migrations.Down(dsn, n)
	case "version":
		var version uint
		var dirty bool
		version, dirty, err = migrations.Version(dsn)
		if err == nil {
			fmt.Printf("version=%d dirty=%t\n", version, dirty)
		}
	case "force":
		if len(os.Args) < 3 {
			usage()
		}
		var v int
		v, err = strconv.Atoi(os.Args[2])
		if err != nil {
			log.Fatalf("force 版本必须是整数: %v", err)
		}
		err = migrations.Force(dsn, v)
	default:
		usage()
	}

	if err != nil {
		log.Fatalf("迁移失败: %v", err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "用法: migrate <up|down [n]|version|force <v>>")
	os.Exit(2)
}
