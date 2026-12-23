package operator

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"tetik/internal/learning"
)

// planHashes lists the approved plans. The path is fixed, relative to the
// repository, so that a command line cannot name its own list.
const planHashes = "docs/lab/HASHES.md"

func editLessons(ctx context.Context, operation string, args []string, out io.Writer) error {
	f := flag.NewFlagSet("lessons "+operation, flag.ContinueOnError)
	f.SetOutput(out)
	root := f.String("paper-controls", "", "isolated Go paper-tools directory")
	if operation == "create" {
		text := f.String("text", "", "owner-reviewed, falsifiable lesson")
		scope := f.String("scope", "", "exact setup or regime scope")
		if err := f.Parse(args); err != nil {
			return help(err)
		}
		if *root == "" || f.NArg() != 0 {
			return errors.New("lessons create requires --paper-controls")
		}
		db, _, err := openPaperControls(ctx, *root)
		if err != nil {
			return err
		}
		defer db.Close()
		id, err := learning.Create(ctx, db, *text, *scope)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, id)
		return err
	}
	if operation == "import" {
		result := f.String("result", "", "Stage D result file")
		if err := f.Parse(args); err != nil {
			return help(err)
		}
		if *root == "" || *result == "" || f.NArg() != 0 {
			return errors.New("lessons import requires --paper-controls and --result")
		}
		db, _, err := openPaperControls(ctx, *root)
		if err != nil {
			return err
		}
		defer db.Close()
		created, err := learning.ImportStageD(ctx, db, *result, planHashes, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%d lessons imported\n", created)
		return err
	}
	lesson := f.Int64("lesson", 0, "lesson ID")
	if operation == "revoke" {
		if err := f.Parse(args); err != nil {
			return help(err)
		}
		if *root == "" || *lesson <= 0 || f.NArg() != 0 {
			return errors.New("lessons revoke requires --paper-controls and --lesson")
		}
		db, _, err := openPaperControls(ctx, *root)
		if err != nil {
			return err
		}
		defer db.Close()
		return learning.Revoke(ctx, db, *lesson, time.Now().UnixMilli())
	}
	episode := f.Int64("episode", 0, "measured closed episode ID")
	verdict := f.String("verdict", "", "support or contradict, as determined by the owner")
	if err := f.Parse(args); err != nil {
		return help(err)
	}
	if *root == "" || f.NArg() != 0 || *lesson <= 0 || *episode <= 0 || (*verdict != "support" && *verdict != "contradict") {
		return errors.New("lessons reinforce requires --paper-controls, --lesson, --episode and --verdict")
	}
	db, _, err := openPaperControls(ctx, *root)
	if err != nil {
		return err
	}
	defer db.Close()
	return learning.Reinforce(ctx, db, *lesson, *episode, *verdict == "support")
}
