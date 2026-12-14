package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fuyaoai/megrez/internal/models"
)

// runModels implements `megrez models <list|install|path>`.
//
// Downloading a model is the one place this tool spends the user's bandwidth and
// disk, so it is always explicit, always shows the size first, and never starts
// on its own.
func runModels(args []string) {
	if len(args) == 0 {
		modelsUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "list":
		fmt.Printf("模型目录：%s\n\n", models.Dir())
		fmt.Printf("%-14s %-8s %-10s %s\n", "ID", "大小", "状态", "说明")
		for _, p := range models.All {
			state := "未安装"
			if p.Installed() {
				state = "已安装"
			}
			fmt.Printf("%-14s %-8s %-10s %s\n", p.ID, fmt.Sprintf("%d MB", p.SizeMB), state, p.Name)
			fmt.Printf("%-14s %-8s %-10s %s\n", "", "", "", p.About)
		}
		fmt.Printf("\n安装：megrez models install <ID>\n")
		fmt.Printf("装好后起服务：见 megrez models install 完成后的提示\n")
	case "path":
		fmt.Println(models.Dir())
	case "probe":
		if len(args) < 2 {
			modelsUsage()
			os.Exit(2)
		}
		p, err := models.Find(args[1])
		if err != nil {
			fail(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, pr := range p.Probes(ctx, 8*time.Second) {
			if pr.Error != "" {
				fmt.Printf("  %-22s 不可用（%s）\n", pr.Host, pr.Error)
				continue
			}
			fmt.Printf("  %-22s %d ms\n", pr.Host, pr.MS)
		}
	case "install":
		if len(args) < 2 {
			modelsUsage()
			os.Exit(2)
		}
		p, err := models.Find(args[1])
		if err != nil {
			fail(err)
		}
		if p.Installed() {
			fmt.Printf("%s 已安装：%s\n\n起服务：\n  %s\n", p.Name, p.Path(), fmt.Sprintf(p.Serve, p.Path()))
			return
		}
		fmt.Printf("即将下载 %s（%d MB）到 %s\n", p.Name, p.SizeMB, p.Path())
		fmt.Printf("来源：HuggingFace 镜像 / ModelScope，自动选可用的一个\n\n")
		var lastLine string
		err = p.Install(context.Background(), func(name string, done, total int64) {
			if total <= 0 {
				return
			}
			line := fmt.Sprintf("\r  %-32s %5.1f%% (%d/%d MB)", name, float64(done)*100/float64(total), done>>20, total>>20)
			if line != lastLine {
				fmt.Print(line)
				lastLine = line
			}
		}, true)
		fmt.Print("\n")
		if err != nil {
			fail(err)
		}
		fmt.Printf("\n✅ 装好了：%s\n\n起服务：\n  %s\n", p.Path(), fmt.Sprintf(p.Serve, p.Path()))
		fmt.Printf("\n然后让 megrez 用它：\n  export MEGREZ_ENHANCE_URL=http://127.0.0.1:18080/v1\n  export MEGREZ_ENHANCE_MODEL=%s\n", p.ID)
	default:
		modelsUsage()
		os.Exit(2)
	}
}

func modelsUsage() {
	fmt.Fprint(os.Stderr, strings.TrimSpace(`
megrez models — 可选模型（核心不需要）

  megrez models list                列出可选模型与安装状态
  megrez models install <ID>        下载并校验
  megrez models probe <ID>          只测各下载源速度
  megrez models path                打印模型目录

模型是 L2 增强层用的：把识别不准的区域交给视觉模型重认。
不装也能用，只是没有这一层。
`) + "\n")
}
