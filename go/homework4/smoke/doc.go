// Package smoke 是端到端冒烟测试：连真实进程和真实数据库，验证主路径。
//
// 测试文件带 //go:build smoke，默认的 go test ./... 不会编译或运行它。
// 冒烟需要先启动服务，再执行：
//
//	SMOKE_BASE_URL=http://localhost:8080 go test -tags smoke -count=1 -v ./smoke
//
// SMOKE_BASE_URL 不写时默认 http://localhost:8080。
//
// 服务开启限流（默认开启）时，冒烟请求遇到 429 会按 Retry-After 自动重试，
// 无需额外配置；想跑得更快可在启动服务时设 RATE_LIMIT_ENABLED=false。
//
// 这里保留一个无构建标签的文件：如果整个目录只有被 tag 排除的文件，
// go build ./... 会报 "build constraints exclude all Go files"。
package smoke
