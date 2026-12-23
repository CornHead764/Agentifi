package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/CornHead764/agentifi/backend/internal/config"
	"github.com/CornHead764/agentifi/backend/internal/service"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// The `mail-senders` subcommand: whether the mail service behind each watched
// mailbox vouches for the senders of the mail that has filed something, which
// is what a mail needs to file a bill on its own. It reads the mailbox and
// writes nothing, so it can be run before relying on the rule.
func mailSendersCommand(ctx context.Context, cfg *config.Config, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("agentifi mail-senders", flag.ContinueOnError)
	fs.SetOutput(out)
	limit := fs.Int("limit", 20, "how many of each mailbox's newest filed mails to check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	db, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	cipher, err := store.NewCipher(cfg.CredentialKey())
	if err != nil {
		return err
	}
	mailbox := service.NewMailbox(db.WithCipher(cipher))
	mailbox.PrivateHosts = cfg.EmailPrivateHosts
	mailbox.AuthServers = cfg.EmailAuthServers
	return checkMailSenders(ctx, db, mailbox, *limit, out)
}

func checkMailSenders(
	ctx context.Context, db *store.Store, mailbox *service.Mailbox, limit int, out io.Writer,
) error {
	spaces, err := db.ListSpaces(ctx)
	if err != nil {
		return err
	}
	for _, space := range spaces {
		connections, err := db.ListEmailConnections(ctx, space.ID)
		if err != nil {
			return err
		}
		for _, connection := range connections {
			if !connection.HasSecret {
				continue
			}
			checks, err := mailbox.CheckSenders(ctx, connection, limit)
			if err != nil {
				return fmt.Errorf("%s: %w", connection.Label, err)
			}
			held := 0
			fmt.Fprintf(out, "%s\n", connection.Label)
			for _, one := range checks {
				said := "verified"
				switch {
				case one.Gone:
					said = "no longer in the mailbox"
				case !one.Verified:
					held++
					said = "would be held: " + one.Doubt
				}
				fmt.Fprintf(out, "  %s  %-45s  %s\n", one.ReceivedAt.Format("2006-01-02"), one.Address, said)
			}
			fmt.Fprintf(out, "  %d checked, %d would be held\n", len(checks), held)
		}
	}
	return nil
}
