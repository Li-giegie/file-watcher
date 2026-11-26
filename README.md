# file-watcher

一个轻量级的 Go 文件/目录变更监控库，附带一个开箱即用的命令行工具。基于轮询 + MD5 内容哈希比对检测文件的 **创建 / 删除 / 修改** 事件，不依赖系统原生 inotify / ReadDirectoryChangesW，跨平台行为一致。

## 特性

- 纯 Go 实现，无第三方依赖（库本身零依赖）
- 轮询 + MD5 哈希比对：即使修改时间变化但内容未变，也不会误报 `MODIFY`
- 支持 `Include` / `Exclude` 正则过滤：`Exclude` 黑名单优先，`Include` 始终作为白名单生效；排除目录时自动跳过其子树
- 事件回调携带完整文件信息（路径、大小、权限、修改时间、内容哈希）
- 支持通过 `context` 控制生命周期，可随时 `Stop()`
- 哈希算法可自定义（实现 `FileHash` 接口即可）

## 目录结构

```
file-watcher/
├── watcher.go               # 核心监控库（package file_watcher）
├── watcher_test.go          # 库测试
└── cmd/
    └── file-watcher/        # 基于 yaml 配置的命令行工具，可对事件执行任意命令
        └── main.go
```

## 安装

```bash
go get github.com/Li-giegie/file-watcher
```

## 库的使用

```go
package main

import (
    "context"
    "log"
    file_watch "github.com/Li-giegie/file-watcher"
)

func main() {
    w := file_watch.NewWatcher("./data", func(id int, kind file_watch.EventKind, info file_watch.FileInfo) error {
        log.Println(id, kind, info.Path)
        return nil
    })

    // 可选配置
    // w.CheckInterval = time.Second      // 轮询间隔，默认 3s
    // w.Include = []string{`\.go$`}       // 只监控 .go 文件（正则，白名单）
    // w.Exclude = []string{`\.git`}       // 排除 .git（正则，黑名单，目录命中时剪掉整个子树）

    if err := w.Serve(context.Background()); err != nil {
        log.Fatalln(err)
    }
}
```

### 核心类型

```go
type HandleFunc func(id int, kind EventKind, info FileInfo) error

type Watcher struct {
    Root          string        // 监控根目录
    CheckInterval time.Duration // 轮询间隔，默认 3s
    Include       []string      // 保留规则（正则）：未配置时监控全部；配置后仅监控匹配的路径
    Exclude       []string      // 忽略规则（正则）：优先级最高，命中即丢弃，目录命中时跳过整个子树
    ErrHandFunc   func(err error) error // walk 遇到错误时的自定义处理
    HandleFunc    HandleFunc    // 事件回调
    FileHash      FileHash      // 哈希实现，默认 MD5
}
```

### 过滤规则（Include / Exclude）

匹配的是包含 `Root` 前缀的完整路径（Windows 下分隔符为 `\`），一条路径的保留判定为：

> **保留 ⇔ 未命中 `Exclude` 且（`Include` 未配置 或 命中 `Include`）**

| Exclude | Include | 实际效果 |
|---|---|---|
| 未配置 | 未配置 | 监控全部 |
| 未配置 | 已配置 | 只监控命中 `Include` 的路径 |
| 已配置 | 未配置 | 监控全部，排除命中 `Exclude` 的路径 |
| 已配置 | 已配置 | 只监控命中 `Include` 且未被 `Exclude` 排除的路径 |

注意：`Exclude` 命中后不再检查 `Include`（黑名单绝对优先）；`Include` 未命中的目录只跳过自身、仍会下钻遍历子项，因此 `Include = []string{`\.go$`}` 可以正常监控各级子目录下的 `.go` 文件。

事件类型：`KindCreate`、`KindDelete`、`KindModify`。

`FileInfo` 包含 `Path`、`Name`、`Size`、`IsDir`、`FileMod`、`ModTime`、`Hash` 字段。

### 自定义哈希

```go
type FileHashSHA256 struct{}

func (FileHashSHA256) FileHash(name string) ([]byte, error) {
    // 读取文件并返回 sha256 摘要
}

w := NewWatcher(root, handler)
w.FileHash = FileHashSHA256{}
```

## 命令行工具 file-watcher

位于 [`cmd/file-watcher/`](cmd/file-watcher/) 目录，通过 YAML 配置文件驱动，在文件事件发生时执行任意命令，并把文件信息以环境变量注入给子进程。

### 构建

```bash
# 本地构建
go build -o file-watcher ./cmd/file-watcher

# 或直接安装到 $GOBIN
go install github.com/Li-giegie/file-watcher/cmd/file-watcher
```

### 使用

```bash
# 生成示例配置文件
./file-watcher -init

# 指定配置文件启动（默认读取当前目录 .file-watch-config.yaml）
./file-watcher -config my-config.yaml
```

### 配置项说明

```yaml
root: "./"                  # 监控根目录
check_interval: 3s          # 轮询间隔（Go duration 格式）
include: []                 # 保留规则（正则，白名单，未配置时监控全部）
exclude: []                 # 忽略规则（正则，黑名单优先，目录命中时跳过整个子树）
print_command: false        # 是否打印执行的命令
skip_root: false            # 是否跳过根目录本身的事件
separator: ""               # 路径分隔符替换："/" 或 "\"，留空不处理
preheat: false              # 预热模式：首轮扫描（id==0）只建缓存不触发命令

# 对所有事件执行的命令
exec:
  - cmd: powershell
    args: [ "-C", "echo", "$Env:FILE_WATCH_PATH" ]

# 按文件 / 目录执行的命令（均可选）
dir_exec:  []
file_exec: []

# 按事件类型 / 文件类型分别执行的命令（均可选）
create_dir_exec:   []
delete_dir_exec:   []
modify_dir_exec:   []
create_file_exec:  []
delete_file_exec:  []
modify_file_exec:  []
```

每次事件按 `exec` → `dir_exec` / `file_exec`（按路径类型二选一）→ 对应事件类型（如 `create_file_exec`）的顺序执行命令。

### 注入的环境变量

子进程中可通过环境变量获取事件详情：

| 环境变量 | 说明 |
|---|---|
| `FILE_WATCH_KIND` | 事件类型数值（0=CREATE, 1=DELETE, 2=MODIFY） |
| `FILE_WATCH_KIND_STR` | 事件类型字符串 |
| `FILE_WATCH_PATH` | 文件/目录绝对路径 |
| `FILE_WATCH_NAME` | 文件/目录名 |
| `FILE_WATCH_SIZE` | 大小（字节） |
| `FILE_WATCH_IS_DIR` | 是否目录（0/1） |
| `FILE_WATCH_IS_DIR_STR` | 是否目录（true/false） |
| `FILE_WATCH_FILEMOD` | 文件权限（数值） |
| `FILE_WATCH_MODTIME` | 修改时间（UnixMilli） |
| `FILE_WATCH_MODTIME_STR` | 修改时间（字符串） |
| `FILE_WATCH_HASH` | 文件内容 MD5（hex） |

## 测试

```bash
FILE_WATCHER_ROOT=./testdata go test -v
```

## License

[MIT](LICENSE)
