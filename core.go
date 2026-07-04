package main

// =============================================
// sophon-dl 核心引擎
// 合并自 Python 版 6 个模块，按 region 注释分区
// =============================================

import (
	"container/list"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// ==================== Config ====================

// Config 运行时配置
type Config struct {
	GameID        string   // hk4e / hkrpg / nap / bh3
	Version       string   // 6.1.0
	Categories    []string // ["10017", "10018"]
	SelectedFiles []string // 精确文件路径，空=整体下载
	OutputDir     string   // ./output
	DataDir       string   // ./pkg_version

	Concurrency        int  // 32
	MaxRetries         int  // 3
	VerifyChunks       bool // true
	VerifyFiles        bool // true
	MaxOpenFiles       int  // 256
	CheckpointInterval int  // 100

	Proxy string // HTTP 代理地址
}

func (c *Config) PkgVersionDir() string {
	return filepath.Join(c.DataDir, c.GameID, c.Version)
}

func (c *Config) ChunkJSONPath() string {
	return filepath.Join(c.DataDir, "chunk", fmt.Sprintf("%s_%s.json", c.GameID, c.Version))
}

func (c *Config) ManifestCacheDir() string {
	return filepath.Join(c.OutputDir, ".manifest_cache")
}

func (c *Config) CheckpointPath() string {
	return filepath.Join(c.OutputDir, ".checkpoint.json")
}

func (c *Config) VerifyReportPath() string {
	return filepath.Join(c.OutputDir, "verify_report.json")
}

func defaultConfig() *Config {
	return &Config{
		Categories:         []string{},
		SelectedFiles:      []string{},
		OutputDir:          "output",
		DataDir:            "pkg_version",
		Concurrency:        32,
		MaxRetries:         3,
		VerifyChunks:       true,
		VerifyFiles:        true,
		MaxOpenFiles:       256,
		CheckpointInterval: 100,
	}
}

// GameDef 游戏定义
type GameDef struct {
	Name string
	Repo string
}

var GAMES = map[string]GameDef{
	"hk4e":  {Name: "原神", Repo: "hk4e"},
	"hkrpg": {Name: "崩坏：星穹铁道", Repo: "hkrpg"},
	"nap":   {Name: "绝区零", Repo: "nap"},
	"bh3":   {Name: "崩坏3", Repo: "bh3"},
}

// 语音包文件名推断（匹配"中文/英文/日文/韩文"或"中文/英语/日语/韩语"）
func guessAudioFilename(categoryName string) string {
	langMap := []struct{ keyword, filename string }{
		{"中", "Audio_Chinese_pkg_version"},
		{"英", "Audio_English(US)_pkg_version"},
		{"日", "Audio_Japanese_pkg_version"},
		{"韩", "Audio_Korean_pkg_version"},
	}
	for _, lm := range langMap {
		if strings.Contains(categoryName, lm.keyword) {
			return lm.filename
		}
	}
	return "Audio_Chinese_pkg_version"
}

// ==================== Data Loader ====================

// ChunkManifestInfo 从 chunk JSON 提取的 manifest 元信息
type ChunkManifestInfo struct {
	CategoryID         string
	CategoryName       string
	ManifestID         string
	ManifestChecksum   string
	ManifestCompSize   int64
	ManifestUncompSize int64
	ChunkURLPrefix     string
	ChunkURLSuffix     string
	ManifestURLPrefix  string
	ManifestURLSuffix  string
	MatchingField      string
}

// FileRecord pkg_version 中每行一个的文件记录
type FileRecord struct {
	RemoteName string
	MD5        string
	FileSize   int64
}

// chunk JSON 原始结构
type chunkJSONRaw struct {
	Data struct {
		Manifests []struct {
			CategoryID   string `json:"category_id"`
			CategoryName string `json:"category_name"`
			Manifest struct {
				ID                string `json:"id"`
				Checksum          string `json:"checksum"`
				CompressedSize   string `json:"compressed_size"`
				UncompressedSize string `json:"uncompressed_size"`
			} `json:"manifest"`
			ChunkDownload struct {
				URLPrefix string `json:"url_prefix"`
				URLSuffix string `json:"url_suffix"`
			} `json:"chunk_download"`
			ManifestDownload struct {
				URLPrefix string `json:"url_prefix"`
				URLSuffix string `json:"url_suffix"`
			} `json:"manifest_download"`
			MatchingField string `json:"matching_field"`
		} `json:"manifests"`
	} `json:"data"`
}

// pkg_version JSONL 行结构
type pkgVersionEntry struct {
	RemoteName string `json:"remoteName"`
	MD5        string `json:"md5"`
	FileSize   int64  `json:"fileSize"`
}

func parseInt64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

// LoadChunkJSON 读取 chunk JSON，返回所有 category 的 manifest 信息
func LoadChunkJSON(config *Config) ([]*ChunkManifestInfo, error) {
	data, err := os.ReadFile(config.ChunkJSONPath())
	if err != nil {
		return nil, fmt.Errorf("读取 chunk JSON 失败: %w", err)
	}

	var raw chunkJSONRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("解析 chunk JSON 失败: %w", err)
	}

	var result []*ChunkManifestInfo
	for _, m := range raw.Data.Manifests {
		info := &ChunkManifestInfo{
			CategoryID:         m.CategoryID,
			CategoryName:       m.CategoryName,
			ManifestID:         m.Manifest.ID,
			ManifestChecksum:   m.Manifest.Checksum,
			ManifestCompSize:   parseInt64(m.Manifest.CompressedSize),
			ManifestUncompSize: parseInt64(m.Manifest.UncompressedSize),
			ChunkURLPrefix:     m.ChunkDownload.URLPrefix,
			ChunkURLSuffix:     m.ChunkDownload.URLSuffix,
			ManifestURLPrefix:  m.ManifestDownload.URLPrefix,
			ManifestURLSuffix:  m.ManifestDownload.URLSuffix,
			MatchingField:      m.MatchingField,
		}
		result = append(result, info)
	}

	return result, nil
}

// LoadFileList 读取 pkg_version JSONL 文件
// 语音包 category 优先尝试 Audio_*_pkg_version，不存在则回退到 pkg_version
func LoadFileList(config *Config, info *ChunkManifestInfo) ([]*FileRecord, error) {
	filename := "pkg_version"
	isAudio := false
	if info.CategoryID != "10017" && strings.Contains(info.CategoryName, "语音") {
		filename = guessAudioFilename(info.CategoryName)
		isAudio = true
	}

	path := filepath.Join(config.PkgVersionDir(), filename)

	if _, err := os.Stat(path); os.IsNotExist(err) {
		// 从 GitHub Raw 自动下载
		rawURL := fmt.Sprintf("https://raw.githubusercontent.com/orilights/pkg_version/main/%s/%s/%s",
			config.GameID, config.Version, filename)
		fmt.Printf("下载文件清单: %s ... ", rawURL)
		if err := downloadFile(rawURL, path); err != nil {
			fmt.Printf("失败(%v)\n", err)
			// 语音包独立文件不存在时，回退到 pkg_version
			if isAudio {
				filename = "pkg_version"
				path = filepath.Join(config.PkgVersionDir(), filename)
				fmt.Printf("  回退使用 pkg_version ... ")
				if _, err2 := os.Stat(path); os.IsNotExist(err2) {
					rawURL2 := fmt.Sprintf("https://raw.githubusercontent.com/orilights/pkg_version/main/%s/%s/%s",
						config.GameID, config.Version, filename)
					if err2 := downloadFile(rawURL2, path); err2 != nil {
						fmt.Printf("失败\n")
						return nil, fmt.Errorf("下载文件清单失败: %w", err2)
					}
				}
				fmt.Printf("完成\n")
			} else {
				return nil, fmt.Errorf("下载文件清单失败: %w", err)
			}
		} else {
			fmt.Printf("完成\n")
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件清单失败: %w", err)
	}

	var records []*FileRecord
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry pkgVersionEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		records = append(records, &FileRecord{
			RemoteName: entry.RemoteName,
			MD5:        entry.MD5,
			FileSize:   entry.FileSize,
		})
	}

	return records, nil
}

// GetAvailableVersions 列出 chunk 目录下该游戏的可用版本
func GetAvailableVersions(config *Config) ([]string, error) {
	chunkDir := filepath.Join(config.DataDir, "chunk")
	entries, err := os.ReadDir(chunkDir)
	if err != nil {
		return nil, fmt.Errorf("无法读取 chunk 目录: %w", err)
	}

	prefix := config.GameID + "_"
	var versions []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".json") {
			ver := strings.TrimPrefix(name, prefix)
			ver = strings.TrimSuffix(ver, ".json")
			versions = append(versions, ver)
		}
	}

	sort.Sort(sort.Reverse(sort.StringSlice(versions)))
	return versions, nil
}

// filterManifestInfos 过滤出选中 category 的 manifest 信息
func filterManifestInfos(allInfos []*ChunkManifestInfo, categories []string) []*ChunkManifestInfo {
	if len(categories) == 0 {
		return allInfos
	}
	catSet := make(map[string]bool)
	for _, c := range categories {
		catSet[c] = true
	}
	var result []*ChunkManifestInfo
	for _, info := range allInfos {
		if catSet[info.CategoryID] {
			result = append(result, info)
		}
	}
	return result
}

// resolveManifestSource 判断 manifest 是本地缓存还是需要从 CDN 下载
func resolveManifestSource(info *ChunkManifestInfo, config *Config) (string, bool) {
	cachePath := filepath.Join(config.ManifestCacheDir(), info.ManifestID)
	if _, err := os.Stat(cachePath); err == nil {
		return cachePath, true
	}
	u := fmt.Sprintf("%s/%s%s", info.ManifestURLPrefix, info.ManifestID, info.ManifestURLSuffix)
	return u, false
}

// downloadFile 从 URL 下载文件到本地路径
func downloadFile(rawURL, destPath string) error {
	resp, err := http.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	os.MkdirAll(filepath.Dir(destPath), 0755)
	return os.WriteFile(destPath, data, 0644)
}

// ==================== Manifest Parser ====================

// ParsedChunk 从 manifest protobuf 解析的 chunk 信息
type ParsedChunk struct {
	ChunkID          string
	Checksum         string
	Offset           int64
	CompressedSize   int64
	UncompressedSize int64
}

// ParsedFile 从 manifest protobuf 解析的文件信息
type ParsedFile struct {
	Path     string
	Chunks   []*ParsedChunk
	IsFolder bool
	Size     int64
	Checksum string
}

// ZSTD 魔数: 0x28 0xB5 0x2F 0xFD
var zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}

func isZstdCompressed(data []byte) bool {
	return len(data) >= 4 && data[0] == 0x28 && data[1] == 0xB5 && data[2] == 0x2F && data[3] == 0xFD
}

// decompressZstd ZSTD 解压，自动检测数据是否已解压
func decompressZstd(data []byte) ([]byte, error) {
	if !isZstdCompressed(data) {
		return data, nil
	}

	decoder, err := zstd.NewReader(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 ZSTD 解码器失败: %w", err)
	}
	defer decoder.Close()

	return decoder.DecodeAll(data, nil)
}

// readVarint 读取 protobuf varint
func readVarint(data []byte, pos int) (uint64, int, error) {
	var result uint64
	var shift uint
	for {
		if pos >= len(data) {
			return 0, pos, fmt.Errorf("读取 varint 时数据意外结束")
		}
		b := data[pos]
		pos++
		result |= uint64(b&0x7F) << shift
		if b&0x80 == 0 {
			break
		}
		shift += 7
		if shift >= 64 {
			return 0, pos, fmt.Errorf("varint 过长")
		}
	}
	return result, pos, nil
}

// parseChunkMsg 解析 Chunk message
func parseChunkMsg(data []byte) *ParsedChunk {
	chunk := &ParsedChunk{}
	pos := 0

	for pos < len(data) {
		key, newPos, err := readVarint(data, pos)
		if err != nil {
			break
		}
		pos = newPos
		fieldNumber := key >> 3
		wireType := key & 0x7

		switch wireType {
		case 2: // length-delimited
			length, newPos2, err := readVarint(data, pos)
			if err != nil {
				return chunk
			}
			pos = newPos2
			if pos+int(length) > len(data) {
				return chunk
			}
			value := data[pos : pos+int(length)]
			pos += int(length)
			switch fieldNumber {
			case 1:
				chunk.ChunkID = string(value)
			case 2:
				chunk.Checksum = string(value)
			}
		case 0: // varint
			value, newPos2, err := readVarint(data, pos)
			if err != nil {
				return chunk
			}
			pos = newPos2
			switch fieldNumber {
			case 3:
				chunk.Offset = int64(value)
			case 4:
				chunk.CompressedSize = int64(value)
			case 5:
				chunk.UncompressedSize = int64(value)
			}
		case 5: // 32-bit
			pos += 4
		case 1: // 64-bit
			pos += 8
		default:
			return chunk
		}
	}

	return chunk
}

// parseFileMsg 解析 File message
func parseFileMsg(data []byte) *ParsedFile {
	pf := &ParsedFile{}
	pos := 0

	for pos < len(data) {
		key, newPos, err := readVarint(data, pos)
		if err != nil {
			break
		}
		pos = newPos
		fieldNumber := key >> 3
		wireType := key & 0x7

		switch wireType {
		case 2: // length-delimited
			length, newPos2, err := readVarint(data, pos)
			if err != nil {
				return pf
			}
			pos = newPos2
			if pos+int(length) > len(data) {
				return pf
			}
			value := data[pos : pos+int(length)]
			pos += int(length)
			switch fieldNumber {
			case 1:
				pf.Path = string(value)
			case 2:
				pf.Chunks = append(pf.Chunks, parseChunkMsg(value))
			case 5:
				pf.Checksum = string(value)
			}
		case 0: // varint
			value, newPos2, err := readVarint(data, pos)
			if err != nil {
				return pf
			}
			pos = newPos2
			switch fieldNumber {
			case 3:
				pf.IsFolder = value != 0
			case 4:
				pf.Size = int64(value)
			}
		case 5:
			pos += 4
		case 1:
			pos += 8
		default:
			return pf
		}
	}

	return pf
}

// parseManifestMsg 解析 Manifest message
func parseManifestMsg(data []byte) []*ParsedFile {
	var files []*ParsedFile
	pos := 0

	for pos < len(data) {
		key, newPos, err := readVarint(data, pos)
		if err != nil {
			break
		}
		pos = newPos
		fieldNumber := key >> 3
		wireType := key & 0x7

		switch wireType {
		case 2:
			length, newPos2, err := readVarint(data, pos)
			if err != nil {
				return files
			}
			pos = newPos2
			if pos+int(length) > len(data) {
				return files
			}
			value := data[pos : pos+int(length)]
			pos += int(length)
			if fieldNumber == 1 {
				files = append(files, parseFileMsg(value))
			}
		case 0:
			_, newPos2, err := readVarint(data, pos)
			if err != nil {
				return files
			}
			pos = newPos2
		case 5:
			pos += 4
		case 1:
			pos += 8
		default:
			return files
		}
	}

	return files
}

// parseManifestBinary 解压并解析 manifest 二进制
func parseManifestBinary(data []byte) ([]*ParsedFile, error) {
	decompressed, err := decompressZstd(data)
	if err != nil {
		return nil, fmt.Errorf("ZSTD 解压失败: %w", err)
	}
	return parseManifestMsg(decompressed), nil
}

// loadManifest 加载 manifest：本地缓存有则读，无则从 CDN 下载并缓存
func loadManifest(info *ChunkManifestInfo, config *Config, httpClient *http.Client) ([]*ParsedFile, error) {
	source, isLocal := resolveManifestSource(info, config)

	var data []byte
	if isLocal {
		data, _ = os.ReadFile(source)
	} else {
		resp, err := httpClient.Get(source)
		if err != nil {
			return nil, fmt.Errorf("manifest 下载失败: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("manifest 下载 HTTP %d", resp.StatusCode)
		}
		data, err = io.ReadAll(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("manifest 读取失败: %w", err)
		}

		// 缓存到本地
		cachePath := filepath.Join(config.ManifestCacheDir(), info.ManifestID)
		os.MkdirAll(filepath.Dir(cachePath), 0755)
		os.WriteFile(cachePath, data, 0644)
	}

	return parseManifestBinary(data)
}

// ==================== Chunk Scheduler ====================

// WriteTarget chunk 写入目标
type WriteTarget struct {
	FilePath string
	Offset   int64
}

// ChunkTask chunk 下载任务
type ChunkTask struct {
	ChunkID      string
	URL          string
	Checksum     string
	UncompSize   int64
	CompSize     int64
	WriteTargets []WriteTarget
}

// ChunkResult chunk 下载结果
type ChunkResult struct {
	ChunkID        string
	Success        bool
	Retries        int
	Error          string
	CompressedSize int64
	Elapsed        float64
}

// DownloadReport 下载报告
type DownloadReport struct {
	TotalChunks          int
	CompletedChunks      int
	FailedChunks         int
	SkippedChunks        int
	TotalBytesDownloaded int64
	TotalElapsed         float64
	FailedList           []ChunkResult
}

// ManifestData manifest 信息 + 解析结果
type ManifestData struct {
	Info        *ChunkManifestInfo
	ParsedFiles []*ParsedFile
}

// ChunkScheduler 调度引擎
type ChunkScheduler struct {
	config     *Config
	checkpoint *Checkpoint
	assembler  *FileAssembler
	httpClient *http.Client
	tasks      map[string]*ChunkTask
	totalCompSize int64
}

func NewChunkScheduler(config *Config, checkpoint *Checkpoint, assembler *FileAssembler) *ChunkScheduler {
	return &ChunkScheduler{
		config:     config,
		checkpoint: checkpoint,
		assembler:  assembler,
		httpClient: newHTTPClient(config),
		tasks:      make(map[string]*ChunkTask),
	}
}

// BuildChunkIndex 跨 manifest 去重，构建 chunk→writeTargets 映射
func (s *ChunkScheduler) BuildChunkIndex(manifestsData []ManifestData, fileLists map[string][]*FileRecord, selectedFiles []string) {
	// path → category 映射
	pathToCategory := make(map[string]bool)
	for _, records := range fileLists {
		for _, r := range records {
			pathToCategory[r.RemoteName] = true
		}
	}

	// 精确文件下载过滤
	var selectedSet map[string]bool
	if len(selectedFiles) > 0 {
		selectedSet = make(map[string]bool)
		for _, f := range selectedFiles {
			selectedSet[f] = true
		}
	}

	for _, md := range manifestsData {
		for _, pf := range md.ParsedFiles {
			if pf.IsFolder {
				continue
			}
			if !pathToCategory[pf.Path] {
				continue
			}
			if selectedSet != nil && !selectedSet[pf.Path] {
				continue
			}

			for _, chunk := range pf.Chunks {
				if _, ok := s.tasks[chunk.ChunkID]; !ok {
					u := fmt.Sprintf("%s/%s%s", md.Info.ChunkURLPrefix, chunk.ChunkID, md.Info.ChunkURLSuffix)
					s.tasks[chunk.ChunkID] = &ChunkTask{
						ChunkID:      chunk.ChunkID,
						URL:          u,
						Checksum:     chunk.Checksum,
						UncompSize:   chunk.UncompressedSize,
						CompSize:     chunk.CompressedSize,
						WriteTargets: []WriteTarget{},
					}
					s.totalCompSize += chunk.CompressedSize
				}
				s.tasks[chunk.ChunkID].WriteTargets = append(
					s.tasks[chunk.ChunkID].WriteTargets,
					WriteTarget{FilePath: pf.Path, Offset: chunk.Offset},
				)
			}
		}
	}

	totalWriteTargets := 0
	for _, t := range s.tasks {
		totalWriteTargets += len(t.WriteTargets)
	}
	fmt.Printf("  索引构建完成: 唯一 chunk %d, 写入目标 %d, 预计下载 %s\n",
		len(s.tasks), totalWriteTargets, formatSize(s.totalCompSize))
}

// RunDownload goroutine worker pool 并发下载
func (s *ChunkScheduler) RunDownload() *DownloadReport {
	var pending []*ChunkTask
	skipped := 0
	for _, task := range s.tasks {
		if s.checkpoint.IsCompleted(task.ChunkID) {
			skipped++
		} else {
			pending = append(pending, task)
		}
	}

	total := len(s.tasks)
	report := &DownloadReport{TotalChunks: total, SkippedChunks: skipped}

	if len(pending) == 0 {
		report.CompletedChunks = total - skipped
		fmt.Println("  所有 chunk 已完成，无需下载")
		return report
	}

	fmt.Printf("  总计: %d chunks, 已完成: %d, 待下载: %d, 并发: %d\n",
		total, skipped, len(pending), s.config.Concurrency)

	taskCh := make(chan *ChunkTask, len(pending))
	resultCh := make(chan ChunkResult, len(pending))

	for _, task := range pending {
		taskCh <- task
	}
	close(taskCh)

	var wg sync.WaitGroup
	for i := 0; i < s.config.Concurrency; i++ {
		wg.Add(1)
		go s.worker(taskCh, resultCh, &wg)
	}

	go func() {
		wg.Wait()
		close(resultCh)
	}()

	startTime := time.Now()
	completed := 0
	failed := 0
	var bytesDownloaded int64
	pendingCount := len(pending)
	done := 0

	for result := range resultCh {
		done++
		if result.Success {
			completed++
			bytesDownloaded += result.CompressedSize
		} else {
			failed++
			report.FailedList = append(report.FailedList, result)
		}

		if done%s.config.CheckpointInterval == 0 {
			s.checkpoint.Save()
		}

		if done%50 == 0 || done == pendingCount {
			elapsed := time.Since(startTime).Seconds()
			speed := float64(0)
			if elapsed > 0 {
				speed = float64(bytesDownloaded) / elapsed / (1024 * 1024)
			}
			pct := float64(done) / float64(pendingCount) * 100
			fmt.Printf("\r进度: %d/%d (%.1f%%) | 速度: %.1f MB/s | 失败: %d          ",
				done, pendingCount, pct, speed, failed)
		}
	}
	fmt.Println()

	s.checkpoint.Save()

	report.CompletedChunks = completed
	report.FailedChunks = failed
	report.TotalBytesDownloaded = bytesDownloaded
	report.TotalElapsed = time.Since(startTime).Seconds()

	return report
}

func (s *ChunkScheduler) worker(taskCh <-chan *ChunkTask, resultCh chan<- ChunkResult, wg *sync.WaitGroup) {
	defer wg.Done()
	for task := range taskCh {
		resultCh <- s.processChunk(task)
	}
}

func (s *ChunkScheduler) processChunk(task *ChunkTask) ChunkResult {
	start := time.Now()
	var lastError string

	for attempt := 0; attempt <= s.config.MaxRetries; attempt++ {
		// 下载
		resp, err := s.httpClient.Get(task.URL)
		if err != nil {
			lastError = err.Error()
			if attempt < s.config.MaxRetries {
				time.Sleep(time.Duration(1<<attempt) * time.Second)
			}
			continue
		}

		if resp.StatusCode != 200 {
			lastError = fmt.Sprintf("HTTP %d", resp.StatusCode)
			resp.Body.Close()
			if attempt < s.config.MaxRetries {
				time.Sleep(time.Duration(1<<attempt) * time.Second)
			}
			continue
		}

		compressedData, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			lastError = err.Error()
			if attempt < s.config.MaxRetries {
				time.Sleep(time.Duration(1<<attempt) * time.Second)
			}
			continue
		}

		// ZSTD 解压
		decompressed, err := decompressZstd(compressedData)
		if err != nil {
			lastError = fmt.Sprintf("ZSTD 解压失败: %v", err)
			if attempt < s.config.MaxRetries {
				time.Sleep(time.Duration(1<<attempt) * time.Second)
			}
			continue
		}

		// chunk MD5 校验
		if s.config.VerifyChunks && task.Checksum != "" {
			if !verifyChunk(decompressed, task.Checksum) {
				actualMD5 := md5Hex(decompressed)
				lastError = fmt.Sprintf("chunk MD5 校验失败: expected=%s, actual=%s", task.Checksum, actualMD5)
				if attempt < s.config.MaxRetries {
					time.Sleep(time.Duration(1<<attempt) * time.Second)
				}
				continue
			}
		}

		// 写入文件
		writeFailed := false
		for _, target := range task.WriteTargets {
			if err := s.assembler.WriteChunk(target.FilePath, decompressed, target.Offset); err != nil {
				lastError = fmt.Sprintf("写入失败 %s: %v", target.FilePath, err)
				writeFailed = true
				break
			}
		}
		if writeFailed {
			if attempt < s.config.MaxRetries {
				time.Sleep(time.Duration(1<<attempt) * time.Second)
			}
			continue
		}

		// 标记完成
		s.checkpoint.MarkCompleted(task.ChunkID)

		return ChunkResult{
			ChunkID:        task.ChunkID,
			Success:        true,
			Retries:        attempt,
			CompressedSize: task.CompSize,
			Elapsed:        time.Since(start).Seconds(),
		}
	}

	return ChunkResult{
		ChunkID: task.ChunkID,
		Success: false,
		Retries: s.config.MaxRetries,
		Error:   lastError,
		Elapsed: time.Since(start).Seconds(),
	}
}

// ==================== File Assembler ====================

// FileAssembler 文件组装器：预分配 + offset 写入 + LRU 句柄管理
type FileAssembler struct {
	outputDir    string
	maxOpenFiles int
	handles      map[string]*os.File
	elements     map[string]*list.Element
	lru          *list.List
	locks        map[string]*sync.Mutex
	metaLock     sync.Mutex
}

func NewFileAssembler(config *Config) *FileAssembler {
	return &FileAssembler{
		outputDir:    config.OutputDir,
		maxOpenFiles: config.MaxOpenFiles,
		handles:      make(map[string]*os.File),
		elements:     make(map[string]*list.Element),
		lru:          list.New(),
		locks:        make(map[string]*sync.Mutex),
	}
}

// Preallocate 预分配文件空间
func (a *FileAssembler) Preallocate(fileRecords []*FileRecord) error {
	os.MkdirAll(a.outputDir, 0755)

	for _, record := range fileRecords {
		absPath := filepath.Join(a.outputDir, filepath.FromSlash(record.RemoteName))
		os.MkdirAll(filepath.Dir(absPath), 0755)

		f, err := os.Create(absPath)
		if err != nil {
			return fmt.Errorf("创建文件失败 %s: %w", absPath, err)
		}
		if record.FileSize > 0 {
			if err := f.Truncate(record.FileSize); err != nil {
				f.Close()
				return fmt.Errorf("预分配失败 %s: %w", absPath, err)
			}
		}
		f.Close()
	}

	return nil
}

func (a *FileAssembler) getHandle(relPath string) (*os.File, *sync.Mutex, error) {
	a.metaLock.Lock()
	defer a.metaLock.Unlock()

	if elem, ok := a.elements[relPath]; ok {
		a.lru.MoveToBack(elem)
		return a.handles[relPath], a.locks[relPath], nil
	}

	// LRU 淘汰
	for len(a.handles) >= a.maxOpenFiles {
		oldest := a.lru.Front()
		if oldest == nil {
			break
		}
		oldestPath := oldest.Value.(string)
		if oldF, ok := a.handles[oldestPath]; ok {
			oldF.Close()
			delete(a.handles, oldestPath)
			delete(a.locks, oldestPath)
			delete(a.elements, oldestPath)
		}
		a.lru.Remove(oldest)
	}

	absPath := filepath.Join(a.outputDir, filepath.FromSlash(relPath))
	f, err := os.OpenFile(absPath, os.O_RDWR, 0644)
	if err != nil {
		return nil, nil, fmt.Errorf("打开文件失败 %s: %w", absPath, err)
	}

	lock := &sync.Mutex{}
	a.handles[relPath] = f
	a.locks[relPath] = lock
	a.elements[relPath] = a.lru.PushBack(relPath)

	return f, lock, nil
}

// WriteChunk 按 offset 写入 chunk 数据
func (a *FileAssembler) WriteChunk(relPath string, data []byte, offset int64) error {
	f, lock, err := a.getHandle(relPath)
	if err != nil {
		return err
	}

	lock.Lock()
	defer lock.Unlock()

	if _, err := f.Seek(offset, 0); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return nil
}

// FinalizeAll 刷盘并关闭所有句柄
func (a *FileAssembler) FinalizeAll() {
	a.metaLock.Lock()
	defer a.metaLock.Unlock()

	for _, f := range a.handles {
		f.Sync()
		f.Close()
	}
	a.handles = make(map[string]*os.File)
	a.locks = make(map[string]*sync.Mutex)
	a.elements = make(map[string]*list.Element)
	a.lru = list.New()
}

// ==================== Verifier ====================

// FileVerifyResult 文件校验结果
type FileVerifyResult struct {
	FilePath string
	Passed   bool
	Expected string
	Actual   string
}

func md5Hex(data []byte) string {
	h := md5.Sum(data)
	return hex.EncodeToString(h[:])
}

// verifyChunk chunk 级 MD5 校验
func verifyChunk(data []byte, expectedChecksum string) bool {
	if expectedChecksum == "" {
		return true
	}
	return md5Hex(data) == strings.ToLower(expectedChecksum)
}

// computeFileMD5 流式计算文件 MD5
func computeFileMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := md5.New()
	buf := make([]byte, 8*1024*1024) // 8MB buffer
	for {
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifyFile(absPath string, expectedMD5 string) (bool, string) {
	if expectedMD5 == "" {
		return true, ""
	}
	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		return false, "<文件不存在>"
	}
	actual, err := computeFileMD5(absPath)
	if err != nil {
		return false, err.Error()
	}
	return actual == strings.ToLower(expectedMD5), actual
}

// VerifyAllFiles 8 goroutine 并发文件级 MD5 校验
func VerifyAllFiles(fileRecords []*FileRecord, config *Config) []*FileVerifyResult {
	total := len(fileRecords)
	results := make([]*FileVerifyResult, 0, total)

	type verifyJob struct {
		record *FileRecord
	}

	jobCh := make(chan verifyJob, total)
	resultCh := make(chan *FileVerifyResult, total)

	for _, r := range fileRecords {
		jobCh <- verifyJob{r}
	}
	close(jobCh)

	workers := 8
	if total < workers {
		workers = total
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				absPath := filepath.Join(config.OutputDir, filepath.FromSlash(job.record.RemoteName))
				passed, actual := verifyFile(absPath, job.record.MD5)
				resultCh <- &FileVerifyResult{
					FilePath: job.record.RemoteName,
					Passed:   passed,
					Expected: job.record.MD5,
					Actual:   actual,
				}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(resultCh)
	}()

	count := 0
	for result := range resultCh {
		results = append(results, result)
		count++
		if count%100 == 0 || count == total {
			fmt.Printf("\r校验: %d/%d          ", count, total)
		}
	}
	fmt.Println()

	return results
}

// ==================== Checkpoint ====================

// Checkpoint 断点续传：持久化已完成 chunkID 集合
type Checkpoint struct {
	path       string
	completed  map[string]bool
	mu         sync.Mutex
	dirtyCount int
}

func NewCheckpoint(config *Config) *Checkpoint {
	return &Checkpoint{
		path:      config.CheckpointPath(),
		completed: make(map[string]bool),
	}
}

func (c *Checkpoint) Load() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	data, err := os.ReadFile(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	var cpData struct {
		CompletedChunks []string `json:"completed_chunks"`
	}
	if err := json.Unmarshal(data, &cpData); err != nil {
		return err
	}

	for _, id := range cpData.CompletedChunks {
		c.completed[id] = true
	}
	return nil
}

func (c *Checkpoint) IsCompleted(chunkID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.completed[chunkID]
}

func (c *Checkpoint) MarkCompleted(chunkID string) {
	c.mu.Lock()
	c.completed[chunkID] = true
	c.dirtyCount++
	c.mu.Unlock()
}

func (c *Checkpoint) Save() error {
	c.mu.Lock()
	if c.dirtyCount == 0 {
		c.mu.Unlock()
		return nil
	}

	ids := make([]string, 0, len(c.completed))
	for id := range c.completed {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	data := struct {
		CompletedChunks []string `json:"completed_chunks"`
		TotalCompleted  int      `json:"total_completed"`
	}{
		CompletedChunks: ids,
		TotalCompleted:  len(ids),
	}

	c.dirtyCount = 0
	c.mu.Unlock()

	os.MkdirAll(filepath.Dir(c.path), 0755)
	tmpPath := c.path + ".tmp"

	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}

	if err := os.WriteFile(tmpPath, jsonData, 0644); err != nil {
		return err
	}

	return os.Rename(tmpPath, c.path)
}

// ==================== Utils ====================

func formatSize(sizeBytes int64) string {
	if sizeBytes == 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	size := float64(sizeBytes)
	i := 0
	for size >= 1024 && i < len(units)-1 {
		size /= 1024
		i++
	}
	return fmt.Sprintf("%.2f %s", size, units[i])
}

func formatTime(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	minutes := int(seconds / 60)
	secs := seconds - float64(minutes*60)
	if minutes < 60 {
		return fmt.Sprintf("%dm %.0fs", minutes, secs)
	}
	hours := minutes / 60
	mins := minutes % 60
	return fmt.Sprintf("%dh %dm", hours, mins)
}

// newHTTPClient 创建 HTTP client，支持代理
func newHTTPClient(config *Config) *http.Client {
	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
	}
	if config.Proxy != "" {
		proxyURL, err := url.Parse(config.Proxy)
		if err == nil {
			transport.Proxy = http.ProxyURL(proxyURL)
		}
	}
	return &http.Client{Transport: transport}
}
