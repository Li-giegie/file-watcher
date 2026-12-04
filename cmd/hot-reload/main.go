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

func main() {
	cfg := ReadConfig()
	go io.Copy(io.Discard, os.Stdin)

	var historyCmd []*exec.Cmd
	var init bool
	var err error
	fw := file_watcher.NewWatcher(cfg.Root,
		func(id int, kind file_watcher.EventKind, info file_watcher.FileInfo) error {
			log.Println("[Active]", id, kind.String(), info.Path)
			if id == 0 {
				if init {
					return nil
				}
				init = true
				historyCmd, err = StartCmd(cfg.Cmd)
				return err
			}
			KillCmd(historyCmd)
			time.Sleep(time.Millisecond * 500)
			historyCmd, err = StartCmd(cfg.Cmd)
			return err
		},
		func(w *file_watcher.Watcher) {
			w.Include = cfg.Include
			w.Exclude = cfg.Exclude
		})
	err = fw.Serve(context.Background())
	if err != nil {
		log.Fatal(err)
	}
}

func StartCmd(cmds []*Cmd) ([]*exec.Cmd, error) {
	result := make([]*exec.Cmd, 0, len(cmds))
	for _, item := range cmds {
		if len(item.Name) == 0 {
			continue
		}
		cmd := exec.Command(item.Name, item.Args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Start()
		if err != nil {
			log.Println("[Start] error:", err, cmd.String())
			return nil, err
		}
		log.Println("[Start]", cmd.Process.Pid, cmd.String())
		if item.IsSync {
			if err = cmd.Wait(); err != nil {
				log.Println("[Wait] error:", err)
				return nil, err
			}
			log.Println("[Wait]", cmd.Process.Pid, cmd.String())
			continue
		}
		result = append(result, cmd)
	}
	return result, nil
}

func KillCmd(cmds []*exec.Cmd) (err error) {
	var errs []error
	for _, cmd := range cmds {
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

func ReadConfig() *Config {
	cfgTmpl := GetConfigTemplateName()
	var (
		root     = flag.String("root", "", "root directory")
		cmd      = flag.String("cmd", "", "多个命令使用 ‘;’ 分割，默认异步执行命令，如果需要同步执行在执行的命令前追加 '~' 符号 示例 ‘~go build -o a.exe .;./a.exe’")
		include  = flag.String("include", "", "包含正则表达式 多条使用 ';' 分割")
		exclude  = flag.String("exclude", "", "排除正则表达式 多条使用 ';' 分割")
		debug    = flag.Bool("debug", false, "debug")
		config   = flag.String("config", "", "配置文件路径")
		init     = flag.Bool("init", false, "初始化配置文件 config指定配置文件名称")
		template = flag.String("tmpl", "", fmt.Sprintf("初始化模板可选值 %q", cfgTmpl))
	)
	flag.Parse()
	if *init {
		Init(*config, *template)
		os.Exit(0)
	}
	var cfg Config
	cfgPath := ".hot-reload.yaml"
	if len(*config) > 0 {
		cfgPath = *config
	}
	if data, err := os.ReadFile(cfgPath); err != nil {
		if *config != "" {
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
	return &cfg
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
	IsSync bool     `yaml:"isSync"`
	Name   string   `yaml:"name"`
	Args   []string `yaml:"args"`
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

func Init(path string, template string) {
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
