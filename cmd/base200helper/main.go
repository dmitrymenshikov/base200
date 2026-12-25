package main

import (
	"flag"
	"fmt"
	"os/user"

	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/logging"
)

func main() {
	path := flag.String("config", config.DefaultPath, "configuration file")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion || flag.Arg(0) == "version" {
		fmt.Println(build.Full())
		return
	}
	cfg, err := config.Load(*path)
	if err != nil {
		logging.Fatalf("load config: %v", err)
	}
	log, err := logging.Setup(cfg.LogDir, "helper", cfg.LogLevel)
	if err != nil {
		logging.Fatalf("setup logging: %v", err)
	}
	baseUser, err := user.Lookup("base200")
	if err != nil {
		logging.Fatalf("lookup base200 user: %v", err)
	}
	var uid uint32
	if _, err := fmt.Sscanf(baseUser.Uid, "%d", &uid); err != nil {
		logging.Fatalf("parse base200 uid: %v", err)
	}
	var gid int
	if _, err := fmt.Sscanf(baseUser.Gid, "%d", &gid); err != nil {
		logging.Fatalf("parse base200 gid: %v", err)
	}
	server := helper.NewServer(cfg.HelperSocket, uid, gid, log)
	if err := server.Serve(); err != nil {
		logging.Fatalf("helper stopped: %v", err)
	}
}
