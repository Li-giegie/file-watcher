package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/Li-giegie/file-watcher"
	"gopkg.in/yaml.v3"
)

const (
	syncChar     = "~"
	cmdSplitChar = ";"
)

var (
	runningCmd    []*exec.Cmd
	readPipeFile  *os.File
	writePipeFile *os.File
	fileWatcher   *file_watcher.Watcher
	config        *Config
)

func main() {
	Init()
	var err error
	readPipeFile, writePipeFile, err = os.Pipe()
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		writePipeFile.Close()
		readPipeFile.Close()
		KillCmd()
	}()

	fileWatcher = file_watcher.NewWatcher(config.Root, Active)
	fileWatcher.Include = config.Include
	fileWatcher.Exclude = config.Exclude
	go func() {
		if err = fileWatcher.Serve(context.Background()); err != nil {
			log.Fatal(err)
		}
	}()

	b := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(b)
		if err != nil {
			println(err.Error())
			os.Exit(1)
		}
		writePipeFile.Write(b[:n])
		input := strings.TrimSpace(string(b[:n]))

		switch input {
		case "exit", "quit", "E", "Q":
			fileWatcher.Stop()
			println("bye~")
			return
		case "restart", "rs", "R":
			fileWatcher.Stop()
			go func() {
				if err = fileWatcher.Serve(context.Background()); err != nil {
					log.Fatal("restart err", err)
				}
			}()
			log.Println("restart")
		case "start", "S":
			go func() {
				if err = fileWatcher.Serve(context.Background()); err != nil {
					log.Println("start error", err)
				}
			}()
			log.Println("start")
		case "stop", "sp":
			fileWatcher.Stop()
			log.Println("stop~")
		case "kill-cmd", "K", "kc":
			KillCmd()
			log.Println("kill-cmd~")
		case "start-cmd", "sc":
			StartCmd()
			log.Println("start-cmd~")
		case "help", "h":
			println(`Command
	start	开启检测	[ S ]
	stop	停止检测	[ st ]
	exit	退出进程	[E | quit | Q ]
	restart	重新启动检测	[rs | R]
	kill-cmd	杀死子进程	[ K | kc ]
	start-cmd	启动子进程	[ sc ]
	help	帮助		[h]`)
		}
	}
}

func Active(batch, batchIndex int, kind file_watcher.EventKind, info file_watcher.FileInfo) (err error) {
	log.Println("[Active]", batch, batchIndex, kind.String(), info.Path)
	if batch == 0 {
		if batchIndex == 0 {
			return StartCmd()
		}
		return nil
	}
	KillCmd()
	time.Sleep(time.Millisecond * 500)
	err = StartCmd()
	return err
}

func StartCmd() error {
	runningCmd = make([]*exec.Cmd, 0, len(config.Cmd))
	for _, item := range config.Cmd {
		if len(item.Name) == 0 {
			continue
		}
		fn := func() error {
			cmd := exec.Command(item.Name, item.Args...)
			cmd.Stdin = readPipeFile
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			err := cmd.Start()
			if err != nil {
				log.Println("[Start] error:", err, cmd.String())
				return err
			}
			log.Println("[Start]", cmd.Process.Pid, cmd.String())
			if item.IsSync {
				if err = cmd.Wait(); err != nil {
					log.Println("[Wait] error:", err)
					return err
				}
				log.Println("[Wait]", cmd.Process.Pid, cmd.String())
				return nil
			}
			runningCmd = append(runningCmd, cmd)
			return nil
		}
		for i := 0; true; i++ {
			err := fn()
			if err == nil {
				break
			}

			if item.ErrRetry == -1 || i < item.ErrRetry {
				time.Sleep(item.RetrySleep)
				log.Println("[Retry]", i+1, "次")
				continue
			}
			return err
		}
	}
	return nil
}

func KillCmd() (err error) {
	var errs []error
	for _, cmd := range runningCmd {
		log.Println("[Kill]", cmd.Process.Pid, cmd.String())
		if err = cmd.Process.Kill(); err != nil {
			errs = append(errs, err)
			log.Println("[Kill] err", cmd.Process.Pid, cmd.String(), err)
			continue
		}
		log.Println("[WAIT]", cmd.Process.Pid, cmd.String())
		if _, err = cmd.Process.Wait(); err != nil {
			errs = append(errs, err)
			log.Println("[Wait] err", cmd.Process.Pid, cmd.String(), err)
			continue
		}
		log.Println("[Release]", cmd.Process.Pid, cmd.String())
		if err = cmd.Process.Release(); err != nil {
			errs = append(errs, err)
			log.Println("[Release] err", cmd.Process.Pid, cmd.String(), err)
			continue
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func Init() {
	cfgTmpl := GetConfigTemplateName()
	var (
		root       = flag.String("root", "", "root directory")
		cmd        = flag.String("cmd", "", "多个命令使用 ‘;’ 分割，默认异步执行命令，如果需要同步执行在执行的命令前追加 '~' 符号 示例 ‘~go build -o a.exe .;./a.exe’")
		include    = flag.String("include", "", "包含正则表达式 多条使用 ';' 分割")
		exclude    = flag.String("exclude", "", "排除正则表达式 多条使用 ';' 分割")
		debug      = flag.Bool("debug", false, "debug")
		configPath = flag.String("config", "", "配置文件路径")
		init       = flag.Bool("init", false, "初始化配置文件 config指定配置文件名称")
		template   = flag.String("tmpl", "", fmt.Sprintf("初始化模板可选值 %q", cfgTmpl))
	)
	flag.Parse()
	if *init {
		InitConfig(*configPath, *template)
		os.Exit(0)
	}
	var cfg Config
	cfgPath := ".hot-reload.yaml"
	if len(*configPath) > 0 {
		cfgPath = *configPath
	}
	if data, err := os.ReadFile(cfgPath); err != nil {
		if *configPath != "" {
			log.Fatalln("readfile", cfgPath, "error:", err)
		}
	} else {
		if err = yaml.Unmarshal(data, &cfg); err != nil {
			log.Fatalln("unmarshal config error:", err)
		}
	}
	if *root != "" {
		cfg.Root = *root
	}
	if *include != "" {
		cfg.Include = strings.Split(*include, ",")
	}
	if *include != "" {
		cfg.Include = strings.Split(*include, cmdSplitChar)
	}
	if *exclude != "" {
		cfg.Exclude = strings.Split(*exclude, cmdSplitChar)
	}
	if *cmd != "" {
		cmds, err := NewCmdsWithStr(*cmd)
		if err != nil {
			log.Fatalln("parse cmd error:", *cmd, err)
		}
		cfg.Cmd = cmds
	}

	if *debug {
		fmt.Printf("root: %q\n", cfg.Root)
		for _, c := range cfg.Cmd {
			fmt.Printf("cmd isSync: %v name: %q %q\n", c.IsSync, c.Name, c.Args)
		}
		fmt.Printf("include: %q\n", cfg.Include)
		fmt.Printf("exclude: %q\n", cfg.Exclude)
	}

	if cfg.Root == "" {
		log.Fatalln("root dir is empty")
	}
	if len(cfg.Cmd) == 0 {
		log.Fatalln("cmd is empty")
	}
	config = &cfg
}

type Config struct {
	Root    string
	Cmd     []*Cmd
	Include []string
	Exclude []string
}

func NewCmdsWithStr(s string) ([]*Cmd, error) {
	cmds := strings.Split(s, cmdSplitChar)
	var result []*Cmd
	for _, item := range cmds {
		if len(item) == 0 {
			continue
		}
		var cmd Cmd
		if strings.HasPrefix(item, syncChar) {
			cmd.IsSync = true
			item = strings.TrimPrefix(item, syncChar)
		}
		worlds, err := ReadWorlds(strings.NewReader(item))
		if err != nil {
			return nil, err
		}
		cmd.Name = worlds[0]
		cmd.Args = worlds[1:]
		result = append(result, &cmd)
	}
	for _, cmd := range result {
		for i, arg := range cmd.Args {
			if strings.Contains(arg, " ") && (!strings.HasPrefix(arg, "\"") || !strings.HasPrefix(arg, "'")) {
				cmd.Args[i] = "\"" + arg + "\""
			}
		}
	}
	return result, nil
}

type Cmd struct {
	ErrRetry   int           `yaml:"errRetry"`
	RetrySleep time.Duration `yaml:"retrySleep"`
	IsSync     bool          `yaml:"isSync"`
	Name       string        `yaml:"name"`
	Args       []string      `yaml:"args"`
}

func ReadWorlds(rd io.Reader) ([]string, error) {
	br := bufio.NewReader(rd)
	buffer := bytes.NewBuffer(make([]byte, 0, 512))
	eofRunes := make([]rune, 0, 4)
	var worlds []string
	byteNum := 0
	runeNum := 0
	rr := 0
	for {
		r, n, err := br.ReadRune()
		if err != nil {
			if err != io.EOF {
				return nil, err
			}
			return worlds, nil
		}
		byteNum += n
		runeNum++
		switch r {
		case ' ', '\t', '\n', '\r':
			continue
		case '\'':
			eofRunes = append(eofRunes, '\'')
		case '"':
			eofRunes = append(eofRunes, '"')
		default:
			buffer.WriteRune(r)
			eofRunes = append(eofRunes, ' ', '\t', '\n', '\r')
		}
		rr, n, err = ReadRunes(br, buffer, eofRunes)
		if err != nil {
			switch r {
			case '\'':
				return nil, fmt.Errorf("unterminated single quote: byte offset %d rune offset %d expected ''' before eof", byteNum, runeNum)
			case '"':
				return nil, fmt.Errorf("unterminated quote: byte offset %d rune offset %d expected '\"' before eof", byteNum, runeNum)
			default:
				worlds = append(worlds, buffer.String())
			}
			return worlds, nil
		}
		byteNum += n
		runeNum += rr

		worlds = append(worlds, buffer.String())
		buffer.Reset()
		eofRunes = eofRunes[:0]
	}
}

func ReadRunes(r io.RuneReader, buffer *bytes.Buffer, re []rune) (char, n int, err error) {
	if len(re) == 0 {
		return 0, 0, nil
	}
	i := 0
	rn := 0
	c := rune(0)
	lastC := rune(0)
	for i < len(re) {
		c, rn, err = r.ReadRune()
		n += rn
		if err != nil {
			return
		}
		char++
		if lastC != '\\' {
			for i2 := range re {
				if c == re[i2] {
					return
				}
			}
		}
		buffer.WriteRune(c)
		lastC = c
	}
	return
}

//go:embed hot-reload-template.yaml
var configTemplateData []byte

func InitConfig(path string, template string) {
	if path == "" {
		path = ".hot-reload.yaml"
	}
	_, err := os.Stat(path)
	if err == nil || os.IsExist(err) {
		log.Fatalln("file", path, "already exists")
	}

	var m map[string]Config
	if err = yaml.Unmarshal(configTemplateData, &m); err != nil {
		log.Fatalln(err)
	}
	cfg, ok := m[template]
	if !ok {
		log.Fatalln("template", template, "not found")
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		log.Fatalln("序列化失败", err)
	}
	if err = os.WriteFile(path, data, os.ModePerm); err != nil {
		log.Fatal("写入文件失败", err)
	}
}

func GetConfigTemplateName() []string {
	var m map[string]Config
	err := yaml.Unmarshal(configTemplateData, &m)
	if err != nil {
		log.Println("加载错误", err)
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
