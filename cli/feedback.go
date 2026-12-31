package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/feedback"
	"github.com/trustabl/shadow-ai/internal/owneronly"
)

// feedbackFolder is where the feedback command writes, in the working folder.
const feedbackFolder = "trustabl-discover-feedback"

const (
	statusNotRecorded = "not-recorded"
	statusLocalScan   = "local-scan"

	whyNotRecorded = "No pass of this source is kept on this machine yet, so this file lists no\n" +
		"calls. You can still open the issue and say what happened."
	whyLocalScan = "This source reads this machine or local repos and makes no network call,\n" +
		"so there are no calls to list. Say in the issue what happened."
)

func newFeedbackCommand(now func() time.Time, d deps) *cobra.Command {
	return &cobra.Command{
		Use:   "feedback ID",
		Short: "Write a source's call log to a local file and print a link to tell us how it went",
		Long: "Write what the last pass of a source sent (method, path template, status,\n" +
			"retries, pages, error codes and time) to ./" + feedbackFolder + "/, and print a\n" +
			"link to a new issue on the public repo with the source, version and status\n" +
			"filled in. Nothing is uploaded and no network call is made. Read the file\n" +
			"before you share any of it.",
		// A fixed message: cobra's own checks would echo the arguments.
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageError("feedback takes one source id, such as: discover feedback okta")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFeedback(cmd, now, d, args[0])
		},
	}
}

func runFeedback(cmd *cobra.Command, now func() time.Time, d deps, arg string) error {
	reg, err := d.registry()
	if err != nil {
		return err
	}
	var info connector.Info
	found := false
	for _, c := range catalog(reg) {
		if c.ID == arg {
			info, found = c, true
			break
		}
	}
	if !found {
		// The argument is never repeated: it could be a path or a value.
		return usageError(`there is no source with that name; "discover sources" lists them`)
	}

	version := currentBuildInfo().Version
	system := runtime.GOOS + "/" + runtime.GOARCH
	day := now().UTC().Format("2006-01-02")
	status := statusLocalScan
	var body bytes.Buffer
	switch info.ID {
	case codeScanInfo().ID, endpointScanInfo().ID:
		err = feedback.WriteEmpty(&body, info.ID, version, system, status, whyLocalScan)
	default:
		dir, derr := stateFolder(cmd, d)
		if derr != nil {
			return derr
		}
		rec, ok, lerr := feedback.Load(dir, info.ID)
		switch {
		case lerr != nil:
			return lerr
		case ok:
			// The link names the version that ran the pass.
			status, version = rec.Status, rec.Version
			if rec.Day != "" {
				day = rec.Day
			}
			err = feedback.WriteLog(&body, rec, system)
		default:
			status = statusNotRecorded
			err = feedback.WriteEmpty(&body, info.ID, version, system, status, whyNotRecorded)
		}
	}
	if err != nil {
		return err
	}

	name := info.ID + "-" + day + ".log"
	if err := writeFeedbackFile(name, body.Bytes()); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Wrote %s/%s\n", feedbackFolder, name)
	fmt.Fprintf(out, "Nothing was uploaded. Read the file, then tell us how %s went:\n%s\n",
		info.ID, feedback.IssueURL(info.ID, version, status))
	return nil
}

// writeFeedbackFile writes data to name in the feedback folder of the working
// folder. The folder is made private when it is made. A folder or a file that
// is a link, or anything else that is not a plain file or folder, is refused,
// and the write cannot leave the folder.
func writeFeedbackFile(name string, data []byte) error {
	info, err := os.Lstat(feedbackFolder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(feedbackFolder, 0o700); err != nil {
			return fmt.Errorf("cannot make the folder %s: %w", feedbackFolder, err)
		}
		if err := owneronly.Folder(feedbackFolder); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("cannot use the folder %s: %w", feedbackFolder, err)
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder; move it away and run the command again", feedbackFolder)
	}
	root, err := os.OpenRoot(feedbackFolder)
	if err != nil {
		return fmt.Errorf("cannot use the folder %s: %w", feedbackFolder, err)
	}
	defer root.Close()

	path := filepath.Join(feedbackFolder, name)
	if fi, err := root.Lstat(name); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file; move it away and run the command again", path)
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := owneronly.File(f, path); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}
