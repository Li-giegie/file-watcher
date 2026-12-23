package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	file_watch "github.com/Li-giegie/file-watcher"
	"gopkg.in/yaml.v3"
)

const defaultConfigFileName = ".file-watch-config.yaml"

type Config struct {
	Root           string        `yaml:"root"`
	CheckInterval  time.Duration `yaml:"check_interval"`
	Include        []string      `yaml:"include"`
	Exclude        []string      `yaml:"exclude"`
	PrintCommand   bool          `yaml:"print_command"`
	SkipRoot       bool          `yaml:"skip_root"`
	Separator      string        `yaml:"separator"`
	Exec           []Command     `yaml:"exec"`
	DirExec        []Command     `yaml:"dir_exec"`
	FileExec       []Command     `yaml:"file_exec"`
	CreateDirExec  []Command     `yaml:"create_dir_exec"`
	DeleteDirExec  []Command     `yaml:"delete_dir_exec"`
	ModifyDirExec  []Command     `yaml:"modify_dir_exec"`
	CreateFileExec []Command     `yaml:"create_file_exec"`
	DeleteFileExec []Command     `yaml:"delete_file_exec"`
	ModifyFileExec []Command     `yaml:"modify_file_exec"`
	Preheat        bool          `yaml:"preheat"`
}

type Command struct {
	Cmd  string   `yaml:"cmd"`
	Args []string `yaml:"args"`
}

var config *Config

func Init() {
	var (
		configFilename     string
		generateDemoConfig bool
		err                error
	)
	flag.StringVar(&configFilename, "config", defaultConfigFileName, "config filename")
	flag.BoolVar(&generateDemoConfig, "init", false, "generate demo config file")
	flag.Parse()
	if generateDemoConfig {
		GenDemoConfigFile(configFilename)
	}
	config, err = OpenConfig(configFilename)
	if err != nil {
		log.Fatalln(err)
	}
}

func main() {
	Init()
	wt := file_watch.Watcher{
		Root:          config.Root,
		CheckInterval: config.CheckInterval,
		Include:       config.Include,
		Exclude:       config.Exclude,
		FileHash:      file_watch.FileHashMD5{},
		HandleFunc: func(batch, batchIndex int, kind file_watch.EventKind, info file_watch.FileInfo) error {
			if config.Preheat && batch == 0 {
				return nil
			}
			if config.SkipRoot && info.IsDir && info.Path == config.Root {
				return nil
			}
			switch config.Separator {
			case "\\":
				info.Path = replaceStringByte(info.Path, '/', '\\')
			case "/":
				info.Path = replaceStringByte(info.Path, '\\', '/')
			}
			var cmds []Command
			switch kind {
			case file_watch.KindCreate:
				if info.IsDir {
					cmds = config.CreateDirExec
				} else {
					cmds = config.CreateFileExec
				}
			case file_watch.KindDelete:
				if info.IsDir {
					cmds = config.DeleteDirExec
				} else {
					cmds = config.DeleteFileExec
				}
			case file_watch.KindModify:
				if info.IsDir {
					cmds = config.ModifyDirExec
				} else {
					cmds = config.ModifyFileExec
				}
			default:
				return errors.New("unknown kind")
			}
			var cmd2 []Command
			if info.IsDir {
				cmd2 = config.DirExec
			} else {
				cmd2 = config.FileExec
			}
			env := append(os.Environ(), FileInfoEnv(kind, &info)...)
			for _, item := range [][]Command{config.Exec, cmd2, cmds} {
				for _, c := range item {
					cmd := exec.Command(c.Cmd, c.Args...)
					if config.PrintCommand {
						log.Println(cmd.String())
					}
					cmd.Stderr = os.Stderr
					cmd.Stdout = os.Stdout
					cmd.Stdin = os.Stdin
					cmd.Env = env
					err := cmd.Run()
					if err != nil {
						return err
					}
				}
			}
			return nil
		},
	}

	if err := wt.Serve(context.Background()); err != nil {
		log.Fatalln(err)
	}
}

func OpenConfig(name string) (*Config, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var cfg Config
	if err = yaml.NewDecoder(file).Decode(&cfg); err != nil {
		return nil, err
	}
	switch cfg.Separator {
	case "", "/", "\\":
	default:
		return nil, errors.New("invalid separator")
	}
	cfg.Root = filepath.Clean(cfg.Root)
	return &cfg, nil
}

func GenDemoConfigFile(name string) {
	cmd := Command{
		Cmd:  "powershell",
		Args: []string{"-C", "echo", `"$Env:FILE_WATCH_KIND $Env:FILE_WATCH_PATH"`},
	}
	if runtime.GOOS != "windows" {
		cmd.Cmd = "bash"
		cmd.Args = []string{"-c", "echo", "$FILE_WATCH_KIND $FILE_WATCH_PATH"}
	}
	data, err := yaml.Marshal(&Config{
		Root:          ".",
		CheckInterval: time.Second * 3,
		Include:       []string{},
		Exclude:       []string{"\\.git", "\\.idea"},
		PrintCommand:  false,
		Separator:     "/",
		Exec: []Command{
			{
				Cmd:  "powershell",
				Args: []string{"-C", "echo", `"$Env:FILE_WATCH_KIND_STR $Env:FILE_WATCH_PATH"`},
			},
		},
		CreateDirExec:  nil,
		DeleteDirExec:  nil,
		ModifyDirExec:  nil,
		CreateFileExec: nil,
		DeleteFileExec: nil,
		ModifyFileExec: nil,
	})
	if err != nil {
		log.Fatalln(err)
	}
	if err = os.WriteFile(name, data, 0666); err != nil {
		log.Fatalln(err)
	}
	os.Exit(0)
}

func replaceStringByte(s string, old, new byte) string {
	if strings.IndexByte(s, old) == -1 {
		return s
	}
	n := []byte(s)
	for i := range n {
		if n[i] == old {
			n[i] = new
		}
	}
	return string(n)
}

func FileInfoEnv(kind file_watch.EventKind, info *file_watch.FileInfo) []string {
	envs := []string{
		"FILE_WATCH_KIND=" + strconv.Itoa(int(kind)),
		"FILE_WATCH_KIND_STR=" + kind.String(),
		"FILE_WATCH_PATH=" + info.Path,
		"FILE_WATCH_NAME=" + info.Name,
		"FILE_WATCH_SIZE=" + strconv.FormatInt(info.Size, 10),
		"FILE_WATCH_IS_DIR=" + strconv.Itoa(bool2int(info.IsDir)),
		"FILE_WATCH_IS_DIR_STR=" + strconv.FormatBool(info.IsDir),
		"FILE_WATCH_FILEMOD=" + strconv.FormatUint(uint64(info.FileMod), 10),
		"FILE_WATCH_MODTIME=" + strconv.FormatInt(info.ModTime.UnixMilli(), 10),
		"FILE_WATCH_MODTIME_STR=" + info.ModTime.String(),
		"FILE_WATCH_HASH=" + hex.EncodeToString(info.Hash),
	}
	return envs
}

func bool2int(bool bool) int {
	if bool {
		return 1
	}
	return 0
}
