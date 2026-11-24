package operator

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"tetik/internal/learning"
)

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
	lesson := f.Int64("lesson", 0, "lesson ID")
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
