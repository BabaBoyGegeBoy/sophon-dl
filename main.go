package main

// =============================================
// 主入口：状态机分流 + 生成阶段 + 下载阶段
// =============================================

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	FORM_FILE    = "download_form.txt"
	CATALOG_FILE = "catalog.txt"
)

var reader = bufio.NewReader(os.Stdin)

func readLine() string {
	line, _ := reader.ReadString('\n')
	return strings.TrimSpace(line)
}

// waitExit 等待用户按回车键后再退出，防止双击运行时窗口闪退
func waitExit() {
	fmt.Println("\n>>> 按回车键退出 <<<")
	readLine()
}

// showFullGuide 显示完整使用步骤指导
func showFullGuide() {
	fmt.Println("========================================")
	fmt.Println("  Sophon Chunk 下载器 (sophon-dl)")
	fmt.Println("========================================")
	fmt.Println()
	fmt.Println("【完整使用步骤】")
	fmt.Println("  第1步: 确保 pkg_version 目录与本程序在同一目录")
	fmt.Println("          获取方式(任选其一):")
	fmt.Println("          A. Git 克隆(推荐):")
	fmt.Println("               git clone https://github.com/orilights/pkg_version.git")
	fmt.Println("          B. 在 GitHub Release 页面下载打包好的 pkg_version_日期.zip")
	fmt.Println("               解压后将 pkg_version 文件夹放到本程序同目录")
	fmt.Println("          C. 在 https://github.com/orilights/pkg_version")
	fmt.Println("               点 Code → Download ZIP，解压后改名 pkg_version")
	fmt.Println()
	fmt.Println("  第2步: 首次运行本程序")
	fmt.Println("          → 自动生成 catalog.txt(资源目录) 和 download_form.txt(下载表单)")
	fmt.Println()
	fmt.Println("  第3步: 用记事本打开 download_form.txt")
	fmt.Println("          → 在要下载的分类行首，删掉 # 号(取消注释)")
	fmt.Println("          → 保存文件")
	fmt.Println()
	fmt.Println("  第4步: 再次运行本程序")
	fmt.Println("          → 确认下载范围后输入 y 开始下载")
	fmt.Println("          → 支持断点续传，中断后重新运行即可继续")
	fmt.Println()
	fmt.Println("========================================")
}

// checkDataDir 检测 pkg_version 数据目录是否存在
func checkDataDir(config *Config) bool {
	if _, err := os.Stat(config.DataDir); os.IsNotExist(err) {
		absDir, _ := filepath.Abs(config.DataDir)
		fmt.Println("\n[错误] 未找到 pkg_version 数据目录!")
		fmt.Println()
		fmt.Printf("  程序在以下位置没有找到 %s 目录:\n", config.DataDir)
		fmt.Printf("    %s\n", absDir)
		fmt.Println()
		fmt.Println("  获取方式(任选其一):")
		fmt.Println("    A. Git 克隆: git clone https://github.com/orilights/pkg_version.git")
		fmt.Println("    B. 在 Release 页面下载打包好的 pkg_version_日期.zip 并解压")
		fmt.Println("    C. 在 https://github.com/orilights/pkg_version")
		fmt.Println("       点 Code → Download ZIP，解压后改名 pkg_version")
		fmt.Println()
		fmt.Println("  完成后，目录结构应为:")
		fmt.Println("    程序目录/")
		fmt.Println("    ├── sophon-dl.exe")
		fmt.Println("    └── pkg_version/        ← 需要这个目录")
		fmt.Println("        ├── chunk/")
		fmt.Println("        └── hk4e/")
		return false
	}
	return true
}

func main() {
	// 退出前等待用户按键，防止双击运行时窗口闪退
	defer waitExit()

	showFullGuide()

	// 状态机：检测表单文件决定走哪个阶段
	if _, err := os.Stat(FORM_FILE); os.IsNotExist(err) {
		runGenerate()
	} else {
		runDownload()
	}
}

// ==================== 生成阶段 ====================

func runGenerate() {
	fmt.Println("\n========== [生成阶段] ==========")

	// 0. 检测 pkg_version 目录
	config := defaultConfig()
	if !checkDataDir(config) {
		return
	}

	// 1. 选游戏
	fmt.Println("\n选择游戏:")
	gameIDs := []string{"hk4e", "hkrpg", "nap", "bh3"}
	for i, gid := range gameIDs {
		fmt.Printf("  %d. %s (%s)\n", i+1, GAMES[gid].Name, gid)
	}

	var gameID string
	for {
		fmt.Print("\n请输入序号 (1-4): ")
		choice := readLine()
		if choice == "" {
			gameID = gameIDs[0]
			break
		}
		n, err := strconv.Atoi(choice)
		if err != nil || n < 1 || n > len(gameIDs) {
			fmt.Printf("  输入无效，请输入 1-%d 之间的数字\n", len(gameIDs))
			continue
		}
		gameID = gameIDs[n-1]
		break
	}

	// 2. 选版本
	config.GameID = gameID

	fmt.Printf("\n游戏: %s\n", GAMES[gameID].Name)
	versions, err := GetAvailableVersions(config)
	if err != nil {
		fmt.Printf("\n错误: 无法获取版本列表: %v\n", err)
		fmt.Println("请确保 pkg_version/chunk 目录存在且包含 chunk JSON 文件")
		return
	}

	fmt.Println("可选版本:")
	showCount := 20
	if len(versions) < showCount {
		showCount = len(versions)
	}
	for i := 0; i < showCount; i++ {
		fmt.Printf("  %s\n", versions[i])
	}
	if len(versions) > showCount {
		fmt.Printf("  ... 共 %d 个版本\n", len(versions))
	}

	var version string
	var manifestInfos []*ChunkManifestInfo
	for {
		fmt.Print("\n请输入版本号 (回车=最新): ")
		version = readLine()
		if version == "" {
			if len(versions) > 0 {
				version = versions[0]
				fmt.Printf("使用最新版本: %s\n", version)
			} else {
				fmt.Println("错误: 必须指定版本号")
				return
			}
		}
		config.Version = version

		// 验证 chunk JSON 是否存在
		fmt.Printf("\n读取 chunk JSON (%s_%s.json)... ", gameID, version)
		manifestInfos, err = LoadChunkJSON(config)
		if err != nil {
			fmt.Printf("失败: %v\n", err)
			fmt.Println("请重新输入版本号(输入回车可用最新版本)")
			continue
		}
		fmt.Printf("%d 个 category\n", len(manifestInfos))
		break
	}

	// 4. 读取每个 category 的 pkg_version
	fmt.Println("\n读取文件清单:")
	fileLists := make(map[string][]*FileRecord)
	for _, info := range manifestInfos {
		fmt.Printf("  [%s] %s: ", info.CategoryID, info.CategoryName)
		records, err := LoadFileList(config, info)
		if err != nil {
			fmt.Printf("失败: %v\n", err)
			return
		}
		fileLists[info.CategoryID] = records
		totalSize := int64(0)
		for _, r := range records {
			totalSize += r.FileSize
		}
		fmt.Printf("%d 文件, %s\n", len(records), formatSize(totalSize))
	}

	// 5. 生成 catalog.txt
	fmt.Print("\n生成 catalog.txt... ")
	catalog := GenerateCatalog(config, manifestInfos, fileLists)
	if err := os.WriteFile(CATALOG_FILE, []byte(catalog), 0644); err != nil {
		fmt.Printf("失败: %v\n", err)
		return
	}
	fmt.Println("完成")

	// 6. 生成 download_form.txt
	fmt.Print("生成 download_form.txt... ")
	form := GenerateFormTemplate(config, manifestInfos)
	if err := os.WriteFile(FORM_FILE, []byte(form), 0644); err != nil {
		fmt.Printf("失败: %v\n", err)
		return
	}
	fmt.Println("完成")

	// ===== 下一步指导 =====
	fmt.Println("\n========================================")
	fmt.Println("  生成完成! 已创建以下文件:")
	fmt.Println("========================================")
	fmt.Printf("  1. %s  → 资源目录(查看有哪些文件可下载)\n", CATALOG_FILE)
	fmt.Printf("  2. %s  → 下载表单(编辑此文件选择下载范围)\n", FORM_FILE)
	fmt.Println()
	fmt.Println("【下一步操作】")
	fmt.Println("  1. 用记事本打开 download_form.txt")
	fmt.Println("  2. 找到要下载的分类，删掉那一行开头的 # 号")
	fmt.Println("     例如下载「游戏本体 + 中文语音」，改成:")
	fmt.Println("       10017   # 游戏资源-外网")
	fmt.Println("       10018   # 语音包-中文-外网")
	fmt.Println("     (行首没有 # 号 = 已选择下载)")
	fmt.Println("  3. 保存文件")
	fmt.Println("  4. 再次双击运行本程序，开始下载")
	fmt.Println("========================================")
}

// ==================== 下载阶段 ====================

func runDownload() {
	fmt.Println("\n========== [下载阶段] ==========")
	fmt.Println("检测到 download_form.txt 存在，进入下载阶段")

	// 1. 解析表单
	form, err := ParseForm(FORM_FILE)
	if err != nil {
		fmt.Printf("\n错误: %v\n", err)
		return
	}

	if err := ValidateForm(form); err != nil {
		fmt.Printf("\n表单无效: %v\n", err)
		fmt.Println()
		fmt.Println("【解决方法】")
		fmt.Println("  方法A: 重新编辑 download_form.txt，删掉要下载项前面的 # 号")
		fmt.Println("  方法B: 删除 download_form.txt，重新运行程序生成新表单")
		return
	}

	config := defaultConfig()
	config.GameID = form.GameID
	config.Version = form.Version
	config.Categories = form.Categories
	config.SelectedFiles = form.SelectedFiles

	// 检测数据目录
	if !checkDataDir(config) {
		return
	}

	// 2. 加载数据计算预计量
	allInfos, err := LoadChunkJSON(config)
	if err != nil {
		fmt.Printf("\n错误: %v\n", err)
		return
	}

	selectedInfos := filterManifestInfos(allInfos, config.Categories)

	// 计算预计文件数和大小
	totalFiles := 0
	totalSize := int64(0)
	for _, info := range selectedInfos {
		records, err := LoadFileList(config, info)
		if err != nil {
			fmt.Printf("\n错误: %v\n", err)
			return
		}
		if len(config.SelectedFiles) > 0 {
			selSet := make(map[string]bool)
			for _, f := range config.SelectedFiles {
				selSet[f] = true
			}
			for _, r := range records {
				if selSet[r.RemoteName] {
					totalFiles++
					totalSize += r.FileSize
				}
			}
		} else {
			totalFiles += len(records)
			for _, r := range records {
				totalSize += r.FileSize
			}
		}
	}

	// 3. 显示摘要并确认
	fmt.Println()
	fmt.Println("----------------------------------------")
	fmt.Print(FormSummary(config, totalFiles, totalSize))
	fmt.Println("----------------------------------------")

	fmt.Println()
	fmt.Println("输入 y 开始下载，输入 n 取消并重新生成表单")
	fmt.Print("是否开始下载？(y/n): ")
	choice := readLine()
	if choice != "y" && choice != "Y" {
		fmt.Println("\n已取消下载。")
		fmt.Println("正在删除旧表单，重新进入生成阶段...")
		os.Remove(FORM_FILE)
		os.Remove(CATALOG_FILE)
		runGenerate()
		return
	}

	// 4. 执行流水线
	executePipeline(config, selectedInfos)
}

// ==================== 流水线编排 ====================

func executePipeline(config *Config, manifestInfos []*ChunkManifestInfo) {
	totalStart := time.Now()

	// Phase A: 数据加载
	fmt.Println("\n--- [Phase A] 数据加载 ---")

	fmt.Println("  A1. 读取文件清单...")
	fileLists := make(map[string][]*FileRecord)
	var allRecords []*FileRecord
	for _, info := range manifestInfos {
		records, err := LoadFileList(config, info)
		if err != nil {
			fmt.Printf("  错误: %v\n", err)
			return
		}
		fileLists[info.CategoryID] = records
		allRecords = append(allRecords, records...)
	}

	fmt.Println("  A2. 下载并解析 manifest...")
	httpClient := newHTTPClient(config)
	var manifestsData []ManifestData
	for _, info := range manifestInfos {
		fmt.Printf("    [%s] %s: ", info.CategoryID, info.CategoryName)
		parsedFiles, err := loadManifest(info, config, httpClient)
		if err != nil {
			fmt.Printf("失败: %v\n", err)
			return
		}
		manifestsData = append(manifestsData, ManifestData{Info: info, ParsedFiles: parsedFiles})
		fmt.Printf("%d 文件\n", len(parsedFiles))
	}

	// Phase B: 索引构建
	fmt.Println("\n--- [Phase B] 索引构建与去重 ---")

	checkpoint := NewCheckpoint(config)
	if err := checkpoint.Load(); err != nil {
		fmt.Printf("  警告: checkpoint 加载失败: %v\n", err)
	}

	assembler := NewFileAssembler(config)
	scheduler := NewChunkScheduler(config, checkpoint, assembler)
	scheduler.BuildChunkIndex(manifestsData, fileLists, config.SelectedFiles)

	// Phase C: 下载与写入
	fmt.Println("\n--- [Phase C] 下载与写入 ---")

	fmt.Println("  C1. 预分配文件空间...")
	var filesToPreallocate []*FileRecord
	if len(config.SelectedFiles) > 0 {
		selSet := make(map[string]bool)
		for _, f := range config.SelectedFiles {
			selSet[f] = true
		}
		for _, records := range fileLists {
			for _, r := range records {
				if selSet[r.RemoteName] {
					filesToPreallocate = append(filesToPreallocate, r)
				}
			}
		}
	} else {
		filesToPreallocate = allRecords
	}

	if err := assembler.Preallocate(filesToPreallocate); err != nil {
		fmt.Printf("  错误: %v\n", err)
		return
	}
	fmt.Printf("  已预分配 %d 个文件\n", len(filesToPreallocate))

	fmt.Println("  C2. 开始并发下载...")
	report := scheduler.RunDownload()

	fmt.Println("  C3. 刷盘...")
	assembler.FinalizeAll()

	// 下载报告
	fmt.Println("\n  --- 下载报告 ---")
	fmt.Printf("    总 chunk 数: %d\n", report.TotalChunks)
	fmt.Printf("    成功: %d\n", report.CompletedChunks)
	fmt.Printf("    失败: %d\n", report.FailedChunks)
	fmt.Printf("    跳过(checkpoint): %d\n", report.SkippedChunks)
	fmt.Printf("    下载量: %s\n", formatSize(report.TotalBytesDownloaded))
	fmt.Printf("    耗时: %s\n", formatTime(report.TotalElapsed))
	if report.TotalElapsed > 0 {
		avgSpeed := float64(report.TotalBytesDownloaded) / report.TotalElapsed
		fmt.Printf("    平均速度: %.1f MB/s\n", avgSpeed/(1024*1024))
	}

	if report.FailedChunks > 0 {
		fmt.Printf("\n  %d 个 chunk 下载失败:\n", report.FailedChunks)
		for i, r := range report.FailedList {
			if i >= 10 {
				fmt.Printf("    ... 共 %d 个失败\n", len(report.FailedList))
				break
			}
			fmt.Printf("    %s: %s\n", r.ChunkID, r.Error)
		}
	}

	// Phase D: 文件级校验
	fmt.Println("\n--- [Phase D] 文件级 MD5 校验 ---")

	var fileResults []*FileVerifyResult
	if config.VerifyFiles && report.FailedChunks == 0 {
		var filesToVerify []*FileRecord
		if len(config.SelectedFiles) > 0 {
			selSet := make(map[string]bool)
			for _, f := range config.SelectedFiles {
				selSet[f] = true
			}
			for _, records := range fileLists {
				for _, r := range records {
					if selSet[r.RemoteName] {
						filesToVerify = append(filesToVerify, r)
					}
				}
			}
		} else {
			filesToVerify = allRecords
		}

		fileResults = VerifyAllFiles(filesToVerify, config)
		filePass := 0
		fileFail := 0
		for _, r := range fileResults {
			if r.Passed {
				filePass++
			} else {
				fileFail++
			}
		}
		fmt.Printf("  校验结果: 通过 %d, 失败 %d, 总计 %d\n", filePass, fileFail, len(fileResults))

		if fileFail > 0 {
			fmt.Printf("\n  %d 个文件校验失败:\n", fileFail)
			failCount := 0
			for _, r := range fileResults {
				if !r.Passed {
					fmt.Printf("    %s\n", r.FilePath)
					fmt.Printf("      expected: %s\n", r.Expected)
					fmt.Printf("      actual:   %s\n", r.Actual)
					failCount++
					if failCount >= 20 {
						fmt.Printf("    ... 更多失败省略\n")
						break
					}
				}
			}
		}
	} else if config.VerifyFiles && report.FailedChunks > 0 {
		fmt.Printf("  跳过文件校验(有 %d 个 chunk 下载失败)\n", report.FailedChunks)
	} else {
		fmt.Println("  文件级校验已禁用")
	}

	// 保存报告
	totalElapsed := time.Since(totalStart).Seconds()
	os.MkdirAll(config.OutputDir, 0755)

	finalReport := map[string]interface{}{
		"config": map[string]string{
			"game_id": config.GameID,
			"version": config.Version,
		},
		"download": map[string]interface{}{
			"total_chunks":           report.TotalChunks,
			"completed_chunks":       report.CompletedChunks,
			"failed_chunks":          report.FailedChunks,
			"skipped_chunks":         report.SkippedChunks,
			"total_bytes_downloaded": report.TotalBytesDownloaded,
			"download_elapsed":       report.TotalElapsed,
		},
		"total_elapsed": totalElapsed,
	}

	reportJSON, _ := json.MarshalIndent(finalReport, "", "  ")
	os.WriteFile(config.VerifyReportPath(), reportJSON, 0644)

	// ===== 最终结果与下一步指导 =====
	fmt.Println("\n========================================")
	fmt.Printf("  完成! 总耗时: %s\n", formatTime(totalElapsed))
	fmt.Println("========================================")
	fmt.Printf("  输出目录: %s\n", config.OutputDir)
	fmt.Printf("  校验报告: %s\n", config.VerifyReportPath())

	if report.FailedChunks > 0 {
		fmt.Println()
		fmt.Println("【下一步操作】")
		fmt.Printf("  有 %d 个 chunk 下载失败，请重新运行本程序继续下载。\n", report.FailedChunks)
		fmt.Println("  程序支持断点续传，已完成的 chunk 会自动跳过。")
		fmt.Println("  直接再次双击本程序，输入 y 确认即可继续。")
		fmt.Println("========================================")
		return
	}

	if fileResults != nil {
		fileFail := 0
		for _, r := range fileResults {
			if !r.Passed {
				fileFail++
			}
		}
		if fileFail > 0 {
			fmt.Println()
			fmt.Println("【下一步操作】")
			fmt.Printf("  有 %d 个文件校验失败。\n", fileFail)
			fmt.Println("  可以删除 output 目录中的失败文件，重新运行本程序补传。")
			fmt.Println("========================================")
			return
		}
	}

	fmt.Println()
	fmt.Println("  所有文件下载并校验成功!")
	fmt.Println("========================================")
}
