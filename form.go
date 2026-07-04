package main

// =============================================
// 表单处理：生成 / 解析 / 校验
// =============================================

import (
	"fmt"
	"os"
	"strings"
)

// FormResult 解析表单的结果
type FormResult struct {
	GameID        string
	Version       string
	Categories    []string
	SelectedFiles []string
}

// GenerateFormTemplate 生成 download_form.txt 内容
func GenerateFormTemplate(config *Config, manifestInfos []*ChunkManifestInfo) string {
	var sb strings.Builder

	sb.WriteString("# ====================================\n")
	sb.WriteString("# Sophon 下载表单\n")
	sb.WriteString("# ====================================\n")
	sb.WriteString("#\n")
	sb.WriteString("# 使用方法:\n")
	sb.WriteString("#   1. 找到下方要下载的分类行\n")
	sb.WriteString("#   2. 删掉那一行开头的 \"# \" (井号+空格)，使其变成有效行\n")
	sb.WriteString("#   3. 保存文件，重新运行程序即可开始下载\n")
	sb.WriteString("#\n")
	sb.WriteString("# 举例:\n")
	sb.WriteString("#   未选择(有#号): # 10017   # 游戏资源-外网     → 不下载\n")
	sb.WriteString("#   已选择(无#号):  10017   # 游戏资源-外网     → 会下载\n")
	sb.WriteString("#\n")
	sb.WriteString("#   要下载「游戏本体 + 中文语音」，改成这样:\n")
	sb.WriteString("#     10017   # 游戏资源-外网\n")
	sb.WriteString("#     10018   # 语音包-中文-外网\n")
	sb.WriteString("#   (其他行保持 # 号即可)\n")
	sb.WriteString("\n")

	sb.WriteString("# ---- 游戏与版本(自动生成，请勿修改)----\n")
	sb.WriteString(fmt.Sprintf("game: %s\n", config.GameID))
	sb.WriteString(fmt.Sprintf("version: %s\n", config.Version))
	sb.WriteString("\n")

	sb.WriteString("# ====================================\n")
	sb.WriteString("# 【方式1】整体下载: 删掉要下载项前面的 \"# \"\n")
	sb.WriteString("# ====================================\n")
	sb.WriteString("#\n")
	sb.WriteString("# 当前所有行都有 # 号(全部未选)，请删掉要下载项的 # 号:\n")
	sb.WriteString("#\n")
	for _, info := range manifestInfos {
		sb.WriteString(fmt.Sprintf("# %s   # %s\n", info.CategoryID, info.CategoryName))
	}
	sb.WriteString("\n")

	sb.WriteString("# ====================================\n")
	sb.WriteString("# 【方式2】精确文件下载(可选，留空则忽略)\n")
	sb.WriteString("# ====================================\n")
	sb.WriteString("# 如果只想下载个别文件，在下方每行填一个路径\n")
	sb.WriteString("#\n")
	sb.WriteString("# !! 重要: catalog.txt 只预览了前5个文件，看不全 !!\n")
	sb.WriteString("# 查看完整文件名请访问(动态目录，可分级浏览):\n")
	sb.WriteString("#   https://files.hk4e.com/\n")
	sb.WriteString("# 在网站中找到需要的文件名，复制后填到下方(删掉#号)\n")
	sb.WriteString("#\n")
	sb.WriteString("# 注意: 如果这里填了文件，上面的方式1会被忽略\n")
	sb.WriteString("#\n")
	sb.WriteString("# 示例(删掉下面的 # 号才会生效):\n")
	sb.WriteString("# YuanShen.exe\n")
	sb.WriteString("# YuanShen_Data/Plugins/PCAvatar.dll\n")

	return sb.String()
}

// GenerateCatalog 生成 catalog.txt 内容
func GenerateCatalog(config *Config, manifestInfos []*ChunkManifestInfo, fileLists map[string][]*FileRecord) string {
	var sb strings.Builder

	gameDef := GAMES[config.GameID]

	sb.WriteString("# Sophon 资源目录\n\n")
	sb.WriteString("## 游戏信息\n")
	sb.WriteString(fmt.Sprintf("- 游戏: %s (%s)\n", gameDef.Name, config.GameID))
	sb.WriteString(fmt.Sprintf("- 版本: %s\n\n", config.Version))

	sb.WriteString("## Category 汇总\n\n")
	sb.WriteString("| Category ID | 名称 | 文件数 | 大小 |\n")
	sb.WriteString("|---|---|---|---|\n")
	for _, info := range manifestInfos {
		records := fileLists[info.CategoryID]
		fileCount := len(records)
		totalSize := int64(0)
		for _, r := range records {
			totalSize += r.FileSize
		}
		sb.WriteString(fmt.Sprintf("| %s | %s | %d | %s |\n",
			info.CategoryID, info.CategoryName, fileCount, formatSize(totalSize)))
	}

	sb.WriteString("\n## 文件列表\n\n")
	for _, info := range manifestInfos {
		records := fileLists[info.CategoryID]
		sb.WriteString(fmt.Sprintf("### %s - %s (%d 个文件)\n\n",
			info.CategoryID, info.CategoryName, len(records)))
		sb.WriteString("| 文件路径 | 大小 |\n")
		sb.WriteString("|---|---|\n")
		limit := 5
		if len(records) < limit {
			limit = len(records)
		}
		for i := 0; i < limit; i++ {
			sb.WriteString(fmt.Sprintf("| %s | %s |\n",
				records[i].RemoteName, formatSize(records[i].FileSize)))
		}
		if len(records) > 5 {
			sb.WriteString(fmt.Sprintf("| ... 共 %d 个文件(完整列表见 https://files.hk4e.com/) | |\n", len(records)))
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

// isAllDigits 判断字符串是否全是数字
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// ParseForm 解析 download_form.txt
func ParseForm(path string) (*FormResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("无法读取表单: %w", err)
	}

	result := &FormResult{
		Categories:    []string{},
		SelectedFiles: []string{},
	}

	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// key: value 格式
		if idx := strings.Index(line, ":"); idx > 0 {
			key := strings.TrimSpace(line[:idx])
			value := strings.TrimSpace(line[idx+1:])
			switch key {
			case "game":
				result.GameID = value
			case "version":
				result.Version = value
			}
			continue
		}

		// 纯数字行 -> category ID
		if isAllDigits(line) {
			result.Categories = append(result.Categories, line)
			continue
		}

		// 其他非空非注释行 -> 文件路径
		result.SelectedFiles = append(result.SelectedFiles, line)
	}

	return result, nil
}

// ValidateForm 校验表单合法性
func ValidateForm(form *FormResult) error {
	if form.GameID == "" {
		return fmt.Errorf("game 不能为空")
	}
	if _, ok := GAMES[form.GameID]; !ok {
		return fmt.Errorf("不支持的游戏: %s", form.GameID)
	}
	if form.Version == "" {
		return fmt.Errorf("version 不能为空")
	}
	if len(form.Categories) == 0 && len(form.SelectedFiles) == 0 {
		return fmt.Errorf("必须指定下载范围（取消注释 category 或填写文件路径）")
	}
	return nil
}

// FormSummary 生成下载摘要字符串
func FormSummary(config *Config, totalFiles int, totalSize int64) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("游戏: %s (%s)\n", GAMES[config.GameID].Name, config.GameID))
	sb.WriteString(fmt.Sprintf("版本: %s\n", config.Version))
	if len(config.SelectedFiles) > 0 {
		sb.WriteString(fmt.Sprintf("范围: 精确文件 %d 个\n", len(config.SelectedFiles)))
	} else {
		sb.WriteString(fmt.Sprintf("范围: categories=%v\n", config.Categories))
	}
	sb.WriteString(fmt.Sprintf("预计: %d 文件 / %s\n", totalFiles, formatSize(totalSize)))
	sb.WriteString(fmt.Sprintf("输出: %s\n", config.OutputDir))
	sb.WriteString(fmt.Sprintf("并发: %d\n", config.Concurrency))
	return sb.String()
}
