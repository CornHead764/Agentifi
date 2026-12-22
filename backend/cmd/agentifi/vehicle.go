package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/CornHead764/agentifi/backend/internal/config"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/service"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// The `vehicle` subcommand: what the account's settings do for a car's
// odometer, for a server being set up from a shell.
func vehicleCommand(ctx context.Context, cfg *config.Config, args []string) error {
	if len(args) == 0 {
		return errors.New("agentifi vehicle: expected `list`, `rate` or `feed-token`")
	}
	flags := flag.NewFlagSet("agentifi vehicle "+args[0], flag.ContinueOnError)
	name := flags.String("name", "", "the vehicle, by its account name or id")
	perYear := flags.Int("miles-per-year", -1, "with rate: the miles it is driven in a year")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}

	db, err := open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	switch args[0] {
	case "list":
		return listVehicles(ctx, db, domain.DateOf(time.Now()), os.Stdout)
	case "rate":
		return setMilesPerYear(ctx, db, *name, *perYear, os.Stdout)
	case "feed-token":
		return issueFeedToken(ctx, db, *name, os.Stdout)
	default:
		return fmt.Errorf("agentifi vehicle: unknown action %q", args[0])
	}
}

func vehicles(ctx context.Context, db *store.Store) ([]store.Account, error) {
	spaces, err := db.ListSpaces(ctx)
	if err != nil {
		return nil, err
	}
	var out []store.Account
	for _, space := range spaces {
		accounts, err := db.ListAccounts(ctx, space.ID, store.AccountQuery{})
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			if account.Type == provider.AssetTypeVehicle {
				out = append(out, account)
			}
		}
	}
	return out, nil
}

// vehicleNamed finds the one vehicle a name or id means.
func vehicleNamed(ctx context.Context, db *store.Store, name string) (store.Account, error) {
	if name = strings.TrimSpace(name); name == "" {
		return store.Account{}, errors.New("agentifi vehicle: --name is required")
	}
	all, err := vehicles(ctx, db)
	if err != nil {
		return store.Account{}, err
	}
	var found []store.Account
	for _, one := range all {
		if strings.EqualFold(one.Name, name) || one.ID.String() == name {
			found = append(found, one)
		}
	}
	switch len(found) {
	case 0:
		return store.Account{}, fmt.Errorf("agentifi vehicle: no vehicle called %q", name)
	case 1:
		return found[0], nil
	default:
		return store.Account{}, fmt.Errorf(
			"agentifi vehicle: %d vehicles are called %q; give the id `agentifi vehicle list` shows", len(found), name)
	}
}

func listVehicles(ctx context.Context, db *store.Store, today domain.Date, out io.Writer) error {
	all, err := vehicles(ctx, db)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tREADING\tREAD ON\tTODAY\tMILES A YEAR")
	for _, one := range all {
		reading, now, rate := "-", "-", "-"
		if one.HasVehicleMileage {
			miles, estimated := domain.ProjectedMileage(
				one.VehicleMileage, one.MileageAsOf, one.MilesPerYear, one.HasMilesPerYear, today)
			reading, now = fmt.Sprint(one.VehicleMileage), fmt.Sprint(miles)
			if estimated {
				now += " (estimated)"
			}
		}
		if one.HasMilesPerYear {
			rate = fmt.Sprint(one.MilesPerYear)
		}
		readOn := "-"
		if !one.MileageAsOf.IsZero() {
			readOn = one.MileageAsOf.String()
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", one.ID, one.Name, reading, readOn, now, rate)
	}
	return table.Flush()
}

func setMilesPerYear(ctx context.Context, db *store.Store, name string, perYear int, out io.Writer) error {
	if perYear < 0 {
		return errors.New("agentifi vehicle rate: --miles-per-year is required, and is zero or more")
	}
	account, err := vehicleNamed(ctx, db, name)
	if err != nil {
		return err
	}
	if account.HasMilesPerYear && account.MilesPerYear == perYear {
		fmt.Fprintf(out, "%s is already at %d miles a year\n", account.Name, perYear)
		return nil
	}
	account.MilesPerYear, account.HasMilesPerYear = perYear, true
	// The price was looked up at the old rate, so it is due again.
	account.ValuedAt = nil
	if err := db.UpdateAccount(ctx, account.SpaceID, &account); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s is driven %d miles a year\n", account.Name, perYear)
	return nil
}

// issueFeedToken prints the token alone, so it can go straight into a file.
func issueFeedToken(ctx context.Context, db *store.Store, name string, out io.Writer) error {
	account, err := vehicleNamed(ctx, db, name)
	if err != nil {
		return err
	}
	token, err := service.NewOdometer(db).IssueToken(ctx, account.SpaceID, account)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, token)
	return err
}
