# sophon-dl

Sophon Chunk 下载器 —— 单 EXE 零依赖的米哈游游戏 chunk 下载工具。

## 功能

- 支持原神 / 星穹铁道 / 绝区零 / 崩坏3 的 chunk 下载
- 交互式生成 `catalog.txt` 资源目录和 `download_form.txt` 下载表单
- 整体 category 下载或精确文件下载
- 32 goroutine 并发下载 + ZSTD 解压
- 跨 manifest chunk 去重
- chunk 级 + 文件级双重 MD5 校验
- 断点续传（checkpoint 原子写入）
- 预分配文件空间 + LRU 句柄管理

## 使用方法

### 1. 准备数据源

将 `pkg_version` 数据源放到程序运行目录（与 `sophon-dl.exe` 同级）。

**获取方式（任选其一）：**

- **A. Git 克隆（推荐，后续可 git pull 更新）**
  ```bash
  git clone https://github.com/orilights/pkg_version.git
  ```
- **B. 在 Release 页面下载**
  下载 `pkg_version_YYYYMMDD.zip` 并解压，将 `pkg_version` 文件夹放到程序同目录
- **C. 在数据源仓库页面直接下载**
  打开 https://github.com/orilights/pkg_version ，点 Code → Download ZIP，解压后改名 `pkg_version`

目录结构：

```
运行目录/
├── sophon-dl.exe
├── pkg_version/          # 数据源
│   ├── chunk/            # chunk JSON
│   │   └── hk4e_6.1.0.json
│   ├── hk4e/
│   │   └── 6.1.0/
│   │       ├── pkg_version
│   │       └── Audio_Chinese_pkg_version
│   └── hk4e_versions.json
├── download_form.txt     # 运行后自动生成
├── catalog.txt           # 运行后自动生成
└── output/               # 下载输出目录
```

### 2. 运行流程

**第一次运行（生成阶段）：**

```
sophon-dl.exe
```

程序会：
1. 交互选择游戏和版本
2. 读取 chunk JSON 和 pkg_version
3. 生成 `catalog.txt`（资源目录）和 `download_form.txt`（下载表单）

**编辑表单：**

打开 `download_form.txt`，取消注释要下载的 category（删掉行首 `# `），或填写精确文件路径。

**第二次运行（下载阶段）：**

```
sophon-dl.exe
```

程序检测到表单存在后进入下载阶段，显示摘要并询问确认，输入 `y` 开始下载。

### 3. 表单格式与示例

`download_form.txt` 生成的原始内容（所有项都被 `#` 注释，表示未选择）：

```
game: hk4e
version: 6.1.0

# 【方式1】整体下载: 删掉要下载项前面的 "# "
# 10017   # 游戏资源-外网
# 10018   # 语音包-中文-外网
# 10019   # 语音包-英文-外网
# 10021   # 语音包-日文-外网
# 10020   # 语音包-韩文-外网

# 【方式2】精确文件下载(可选，留空则忽略)
# YuanShen.exe
# YuanShen_Data/Plugins/PCAvatar.dll
```

**示例1：下载游戏本体 + 中文语音**

删掉 `10017` 和 `10018` 行首的 `# `（注意井号和空格都要删）：

```
game: hk4e
version: 6.1.0

# 【方式1】整体下载: 删掉要下载项前面的 "# "
 10017   # 游戏资源-外网
 10018   # 语音包-中文-外网
# 10019   # 语音包-英文-外网
# 10021   # 语音包-日文-外网
# 10020   # 语音包-韩文-外网
```

**示例2：只下载单个文件**

方式1 全部保持注释，在方式2 区域填入文件路径（删掉 `#`）：

```
game: hk4e
version: 6.1.0

# 【方式1】整体下载: 删掉要下载项前面的 "# "
# 10017   # 游戏资源-外网
# 10018   # 语音包-中文-外网

# 【方式2】精确文件下载
YuanShen.exe
YuanShen_Data/Plugins/PCAvatar.dll
```

> 注意：方式2 填了内容后，方式1 会被忽略。
>
> 提示：catalog.txt 只预览了每个分类前 5 个文件，看不全。查看完整文件名请访问
> `https://files.hk4e.com/`（动态目录，可分级浏览），找到需要的文件名后填入表单。

## 编译

```bash
cd sophon-dl
go build -o sophon-dl.exe .
```

依赖：Go 1.21+，`github.com/klauspost/compress/zstd`

## 项目结构

```
sophon-dl/
├── main.go     # 主入口、状态机分流、生成/下载阶段、流水线编排
├── core.go     # 核心引擎（8 个 region：Config/DataLoader/ManifestParser/Scheduler/Assembler/Verifier/Checkpoint/Utils）
├── form.go     # 表单生成/解析/校验、catalog 生成
├── go.mod
└── go.sum
```

## 技术要点

| 模块 | 实现 |
|---|---|
| Manifest 解析 | 手写 protobuf varint + wire format（无 .proto 依赖） |
| ZSTD 解压 | github.com/klauspost/compress/zstd |
| 并发下载 | goroutine worker pool + channel |
| 文件组装 | 预分配 Truncate + Seek/Write + LRU 句柄管理 |
| 断点续传 | JSON checkpoint + tmp/rename 原子写 |
| 校验 | chunk MD5（下载时）+ 文件 MD5（下载后 8 goroutine 并发） |
