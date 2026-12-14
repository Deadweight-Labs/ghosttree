package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Deadweight-Labs/ghosttree/internal/client"
	"github.com/Deadweight-Labs/ghosttree/internal/config"
	"github.com/Deadweight-Labs/ghosttree/internal/links"
)

const sessionUsage = `usage: ctx session share <id> [--off]
       ctx session share --default off [--project <remote>]
       ctx session share --default on|--backfill [--project <remote>]

  share <id>   give the members of the project read access to this session's
               transcript (--off takes the release back). Only the owner of a
               session may do this; project owners and leads read every
               transcript of their project anyway.
  --default    off: your new sessions of the project stay private again
               (sessions already shared stay shared). on: prints the web page
               where you switch it on; making transcripts readable for all
               members, guests included, is done there, not from a command.
  --backfill   counts your private sessions of the project and prints the web
               page where you share them.
  --project    a remote like github.com/owner/repo; default: this repository.`

// cmdSession bündelt Befehle zu Sessions. Bisher: Freigabe des Transkripts.
func cmdSession(args []string, stdout io.Writer) int {
	if len(args) == 0 || args[0] != "share" {
		fmt.Fprintln(stdout, sessionUsage)
		return 2
	}
	rest := args[1:]
	shared := true
	var idArg, def, project string
	var backfill bool
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "--off":
			shared = false
		case a == "--backfill":
			backfill = true
		case a == "--default" || a == "--project":
			if i+1 >= len(rest) {
				fmt.Fprintln(stdout, sessionUsage)
				return 2
			}
			i++
			if a == "--default" {
				def = rest[i]
			} else {
				project = rest[i]
			}
		case strings.HasPrefix(a, "--default="):
			def = strings.TrimPrefix(a, "--default=")
		case strings.HasPrefix(a, "--project="):
			project = strings.TrimPrefix(a, "--project=")
		case len(a) > 0 && a[0] == '-':
			fmt.Fprintln(stdout, sessionUsage)
			return 2
		case idArg == "":
			idArg = a
		default:
			fmt.Fprintln(stdout, sessionUsage)
			return 2
		}
	}
	setting := def != "" || backfill
	if setting && (idArg != "" || (def != "" && backfill)) || (!setting && project != "") {
		fmt.Fprintln(stdout, sessionUsage)
		return 2
	}
	if def != "" && def != "on" && def != "off" {
		fmt.Fprintln(stdout, sessionUsage)
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(stdout, err)
		return 1
	}
	c := client.New(cfg)
	if setting {
		return cmdSessionShareSetting(c, cfg.Machine, project, def, backfill, stdout)
	}
	id, err := strconv.ParseInt(idArg, 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintln(stdout, sessionUsage)
		return 2
	}
	if err := c.ShareSession(id, shared); err != nil {
		fmt.Fprintf(stdout, "share session: %v\n", err)
		return 1
	}
	if shared {
		fmt.Fprintf(stdout, "session %d shared with the members of its project\n", id)
	} else {
		fmt.Fprintf(stdout, "session %d is private again\n", id)
	}
	proj := requestProjectAxes(cfg.Machine).Project
	env := links.Env{Builder: cliBuilder(cfg, proj), API: c, Project: proj}
	if ref, err := links.ParseRef("session:" + strconv.FormatInt(id, 10)); err == nil {
		if card, err := env.Resolve(ref); err == nil {
			cliCard(stdout, card)
		}
	}
	return 0
}

// cmdSessionShareSetting is the per-project setting (REQ-833). Reading it and
// switching it off work from the command line. Switching it on and sharing
// what exists make private transcripts readable for a project, which only a
// person in a web session may do (the server refuses a token): here they print
// the address of the page, with the count for the backfill.
func cmdSessionShareSetting(c *client.Client, machine, project, def string, backfill bool, stdout io.Writer) int {
	if project == "" {
		project = requestProjectAxes(machine).Project
	}
	if project == "" {
		fmt.Fprintln(stdout, "no project: pass --project <remote>, for example github.com/owner/repo")
		return 2
	}
	page := strings.TrimSuffix(c.ServerURL(), "/") + "/ui/settings#sessions"
	if def == "off" {
		if err := c.SetSessionShareDefault(project, false); err != nil {
			fmt.Fprintf(stdout, "share sessions: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "your new sessions in %s stay private; sessions already shared stay shared\n", project)
		return 0
	}
	if backfill {
		n, err := c.BackfillSessionShare(project, false)
		if err != nil {
			fmt.Fprintf(stdout, "share sessions: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "%d of your private sessions in %s could be shared with its members (guests included)\n", n, project)
	}
	fmt.Fprintf(stdout, "switching on and sharing existing sessions is done by you in the web page, not from here:\n%s\n", page)
	return 1
}
