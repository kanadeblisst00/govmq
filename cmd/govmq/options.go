package main

import (
	"flag"
	"io"
	"net"
	"strconv"
	"strings"
)

const commandUsage = "用法: govmq [serve|run [-H 主机] [-p 端口]|init|app:init|notify:work [--once]|worker [--once]|healthcheck]"

type commandError string

func (e commandError) Error() string { return string(e) }

type commandOptions struct {
	Name, Host, Port string
	Once, Help       bool
}

func parseCommand(args []string) (commandOptions, error) {
	o := commandOptions{Name: "serve"}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		o.Name, args = args[0], args[1:]
	}
	if o.Name == "help" {
		o.Help = true
		return o, nil
	}
	flags := flag.NewFlagSet("govmq", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&o.Help, "help", false, "显示命令用法")
	flags.BoolVar(&o.Help, "h", false, "显示命令用法")
	switch o.Name {
	case "serve", "run":
		flags.StringVar(&o.Host, "host", "", "监听主机")
		flags.StringVar(&o.Host, "H", "", "监听主机")
		flags.StringVar(&o.Port, "port", "", "监听端口")
		flags.StringVar(&o.Port, "p", "", "监听端口")
	case "notify:work", "worker":
		flags.BoolVar(&o.Once, "once", false, "处理一批后退出")
	case "init", "app:init", "healthcheck":
	default:
		return o, commandError(commandUsage)
	}
	// ThinkPHP accepted attached values on its short server options.
	expanded := make([]string, 0, len(args))
	for _, arg := range args {
		if len(arg) > 2 && (strings.HasPrefix(arg, "-H") || strings.HasPrefix(arg, "-p") && !strings.HasPrefix(arg, "-port")) {
			expanded = append(expanded, arg[:2], arg[2:])
		} else {
			expanded = append(expanded, arg)
		}
	}
	if err := flags.Parse(expanded); err != nil || flags.NArg() > 0 {
		return o, commandError("命令参数错误。" + commandUsage)
	}
	if o.Port != "" {
		port, err := strconv.ParseUint(o.Port, 10, 16)
		if err != nil || port == 0 {
			return o, commandError("监听端口必须为 1 至 65535 的整数")
		}
	}
	return o, nil
}

func (o commandOptions) listenAddress(configured string) (string, error) {
	if o.Host == "" && o.Port == "" {
		return configured, nil
	}
	host, port, err := net.SplitHostPort(configured)
	if err != nil {
		return "", commandError("LISTEN_ADDR 格式错误，请使用 主机:端口")
	}
	if o.Host != "" {
		host = strings.Trim(o.Host, "[]")
	}
	if o.Port != "" {
		port = o.Port
	}
	return net.JoinHostPort(host, port), nil
}
