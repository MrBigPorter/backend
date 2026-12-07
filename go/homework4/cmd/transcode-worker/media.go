package main

// 本文件把 ffprobe/ffmpeg 包成两个动作：probe 读视频信息，transcode 生成 HLS。
// 全部用 exec.CommandContext + 参数数组，不经过 shell：
// 文件名不来自用户，但参数数组本身也杜绝了 shell 注入和引号转义问题。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// errNoVideoStream 表示文件能打开但没有视频流（纯音频、损坏的容器等）。
// 这是永久失败：重试多少次结果都一样。
var errNoVideoStream = errors.New("视频流不存在")

// videoInfo 是 ffprobe 读出来的最小信息集合，足够决定 remux 还是转码。
type videoInfo struct {
	Duration   time.Duration
	Width      int
	Height     int
	VideoCodec string // 例：h264、vp9
	AudioCodec string // 空字符串表示没有音轨
}

// mediaProcessor 是 worker 用到的媒体能力。
// 抽成接口是为了测试：真实实现调 ffmpeg，测试里换成 fake。
type mediaProcessor interface {
	// probe 读取时长、宽高、编码。
	probe(ctx context.Context, path string) (videoInfo, error)
	// transcode 生成 HLS 到 outDir：index.m3u8 + seg_00000.ts...
	transcode(ctx context.Context, inPath, outDir string, info videoInfo, copyOnly bool) error
}

// ffprobeOutput 只声明用到的字段；ffprobe 的 JSON 字段很多，忽略即可。
type ffprobeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"` // 秒，字符串形式
	} `json:"format"`
}

// ffmpegMedia 是 mediaProcessor 的真实实现，持有可执行路径与转码参数。
type ffmpegMedia struct {
	ffmpegPath     string
	ffprobePath    string
	maxHeight      int
	segmentSeconds int
	threads        int
}

var _ mediaProcessor = (*ffmpegMedia)(nil)

func (m *ffmpegMedia) probe(ctx context.Context, path string) (videoInfo, error) {
	// -of json：结构化输出，避免解析人类可读文本。
	// -show_streams/-show_format：流信息（编码/宽高）和容器信息（时长）。
	cmd := exec.CommandContext(ctx, m.ffprobePath,
		"-v", "error",
		"-of", "json",
		"-show_streams",
		"-show_format",
		path,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	killProcessGroup(ctx, cmd)

	out, err := cmd.Output()
	if err != nil {
		return videoInfo{}, fmt.Errorf("ffprobe 失败: %w: %s", err, truncate(stderr.String()))
	}

	var parsed ffprobeOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return videoInfo{}, fmt.Errorf("解析 ffprobe 输出: %w", err)
	}

	var info videoInfo
	foundVideo := false
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			// 有的容器带封面图（mjpeg/png）也算 video 流，跳过它们。
			if s.Width == 0 || s.Height == 0 {
				continue
			}
			if !foundVideo {
				info.Width = s.Width
				info.Height = s.Height
				info.VideoCodec = s.CodecName
				foundVideo = true
			}
		case "audio":
			if info.AudioCodec == "" {
				info.AudioCodec = s.CodecName
			}
		}
	}
	if !foundVideo {
		return videoInfo{}, errNoVideoStream
	}

	if secs, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && secs > 0 {
		info.Duration = time.Duration(secs * float64(time.Second))
	}
	return info, nil
}

func (m *ffmpegMedia) transcode(ctx context.Context, inPath, outDir string, info videoInfo, copyOnly bool) error {
	args := ffmpegArgs(inPath, outDir, info, copyOnly, m.maxHeight, m.segmentSeconds, m.threads)

	cmd := exec.CommandContext(ctx, m.ffmpegPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	killProcessGroup(ctx, cmd)

	if err := cmd.Run(); err != nil {
		// ffmpeg 的 stderr 很长，只留尾部；不包含文件内容，只有处理日志。
		return fmt.Errorf("ffmpeg 失败: %w: %s", err, truncate(stderr.String()))
	}
	return nil
}

// ffmpegArgs 是纯函数：同样的输入永远得到同样的参数，方便单测。
//
// copyOnly=true（H.264 + AAC）时 -c copy：不重新编码，秒级完成，画质无损。
// 否则统一转成 H.264/AAC 720p 单码率，保证浏览器都能播。
func ffmpegArgs(inPath, outDir string, info videoInfo, copyOnly bool, maxHeight, segmentSeconds, threads int) []string {
	args := []string{
		"-nostdin", // 不允许 ffmpeg 读 stdin，容器里 stdin 可能是 tty
		"-y",       // 输出已存在直接覆盖（outDir 是新建的临时目录）
		"-i", inPath,
	}

	if copyOnly {
		// 视频和音频都直接拷贝，只重新封装成 HLS。
		args = append(args, "-c", "copy")
	} else {
		height := evenHeight(info.Height, maxHeight)
		args = append(args,
			"-c:v", "libx264",
			"-preset", "veryfast",
			"-crf", "23",
			// scale=-2:H：高度定死在 H，宽度按比例自动算并取偶数
			// （H.264 要求宽高都是偶数）。
			"-vf", "scale=-2:"+strconv.Itoa(height),
			"-c:a", "aac",
			"-b:a", "128k",
		)
	}
	// 限制线程数：一个 worker 同时只跑一个任务，线程太多会和其他任务抢 CPU。
	args = append(args, "-threads", strconv.Itoa(threads))

	args = append(args,
		"-f", "hls",
		"-hls_time", strconv.Itoa(segmentSeconds), // 每个切片的目标时长
		"-hls_playlist_type", "vod", // 点播：manifest 结束时带 #EXT-X-ENDLIST
		"-hls_segment_filename", filepath.Join(outDir, "seg_%05d.ts"),
		filepath.Join(outDir, "index.m3u8"),
	)
	return args
}

// evenHeight 取「源高度与上限的较小值」，并向下取偶数。
func evenHeight(srcHeight, maxHeight int) int {
	h := srcHeight
	if maxHeight > 0 && h > maxHeight {
		h = maxHeight
	}
	if h < 2 {
		h = 2
	}
	return h - h%2
}

// outputDimensions 预测转码后的宽高：
// copy 时与原视频一致；缩放时高度取 evenHeight，宽度按比例取偶数。
func outputDimensions(info videoInfo, copyOnly bool, maxHeight int) (int, int) {
	if copyOnly {
		return info.Width, info.Height
	}
	height := evenHeight(info.Height, maxHeight)
	if info.Height <= 0 {
		return 0, height
	}
	width := int(float64(info.Width)*float64(height)/float64(info.Height) + 0.5)
	width -= width % 2
	if width < 2 {
		width = 2
	}
	return width, height
}

// killProcessGroup 让子进程独占一个进程组；ctx 取消时杀掉整组，
// 避免 ffmpeg 派生出的子进程变成孤儿。
func killProcessGroup(_ context.Context, cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true

	// CommandContext 默认只 Kill 进程本身；这里改成向负 pid（进程组）发信号。
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// truncate 只保留 stderr 最后 500 字节，避免日志被 ffmpeg 输出淹没。
func truncate(s string) string {
	s = strings.TrimSpace(s)
	const limit = 500
	if len(s) <= limit {
		return s
	}
	return "..." + s[len(s)-limit:]
}
