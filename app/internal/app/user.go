package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mikael-titinovskii/orr-server/internal/store"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// orr user manages the accounts people sign in with. It writes to the same
// database `serve` opens; a change is picked up on the account's next sign-in,
// so the server need not be restarted or even running.

// minPasswordLength is the only rule: long enough to matter, with no composition
// requirements that push people toward predictable substitutions.
const minPasswordLength = 8

func newUserCommand(output io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "manage dashboard accounts",
		Args:  noPositionalArgs("user"),
		RunE:  func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	cmd.AddCommand(
		newUserAddCommand(output),
		newUserPasswdCommand(output),
		newUserRemoveCommand(output),
		newUserListCommand(output),
	)
	return cmd
}

func newUserAddCommand(output io.Writer) *cobra.Command {
	var (
		env       envFlags
		fromStdin bool
	)
	cmd := &cobra.Command{
		Use:   "add <email>",
		Short: "create an account with a password",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return errors.New("usage: orr user add [--env .env] <email>")
			}
			return nil
		},
		RunE: func(_ *cobra.Command, args []string) error {
			return runUserAdd(output, env.path, env.prefer, args[0], fromStdin)
		},
	}
	env.add(cmd)
	cmd.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the password from standard input instead of prompting")
	return cmd
}

func newUserPasswdCommand(output io.Writer) *cobra.Command {
	var (
		env       envFlags
		fromStdin bool
	)
	cmd := &cobra.Command{
		Use:   "passwd [email]",
		Short: "set a new password for an account",
		Long: "Set a password on an existing account. On a Dex-created account this is\n" +
			"how the person gains a password as well, so the two doors reach one identity.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			email := ""
			if len(args) == 1 {
				email = args[0]
			}
			return runUserPasswd(output, env.path, env.prefer, email, fromStdin)
		},
	}
	env.add(cmd)
	cmd.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the password from standard input instead of prompting")
	return cmd
}

func newUserRemoveCommand(output io.Writer) *cobra.Command {
	var (
		env envFlags
		yes bool
	)
	cmd := &cobra.Command{
		Use:   "remove <email>",
		Short: "delete an account; claimed keys and history are kept",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 1 {
				return errors.New("usage: orr user remove [--env .env] <email>")
			}
			return nil
		},
		RunE: func(_ *cobra.Command, args []string) error {
			return runUserRemove(output, env.path, env.prefer, args[0], yes)
		},
	}
	env.add(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}

func newUserListCommand(output io.Writer) *cobra.Command {
	var env envFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "list accounts",
		Args:  noPositionalArgs("user list"),
		RunE: func(*cobra.Command, []string) error {
			return runUserList(output, env.path, env.prefer)
		},
	}
	env.add(cmd)
	return cmd
}

func runUserAdd(output io.Writer, envPath string, preferEnvFile bool, rawEmail string, fromStdin bool) error {
	email := normalizeEmail(rawEmail)
	if !validEmail(email) {
		return fmt.Errorf("a valid email is required")
	}
	db, err := openUserStore(envPath, preferEnvFile)
	if err != nil {
		return err
	}
	defer db.Close()

	password, err := promptNewPassword(output, fromStdin)
	if err != nil {
		return err
	}
	if len(password) < minPasswordLength {
		return fmt.Errorf("password must be at least %d characters", minPasswordLength)
	}
	hash, err := hashPassword(password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	// Create the account if it is new; Setting the password on an existing row is
	// what lets a Dex-created account also carry a password.
	if _, err := db.UpsertUser(email, "", time.Now()); err != nil {
		return err
	}
	if _, err := db.SetPassword(email, hash); err != nil {
		return err
	}
	fmt.Fprintf(output, "account %s is ready\n", email)
	return nil
}

func runUserPasswd(output io.Writer, envPath string, preferEnvFile bool, rawEmail string, fromStdin bool) error {
	email := normalizeEmail(rawEmail)
	if email == "" {
		email = normalizeEmail(promptLine(output, "email: "))
	}
	if !validEmail(email) {
		return fmt.Errorf("a valid email is required")
	}
	db, err := openUserStore(envPath, preferEnvFile)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, ok, err := db.User(email); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("no account for %s", email)
	}
	password, err := promptNewPassword(output, fromStdin)
	if err != nil {
		return err
	}
	if len(password) < minPasswordLength {
		return fmt.Errorf("password must be at least %d characters", minPasswordLength)
	}
	hash, err := hashPassword(password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if _, err := db.SetPassword(email, hash); err != nil {
		return err
	}
	fmt.Fprintf(output, "password updated for %s\n", email)
	return nil
}

func runUserRemove(output io.Writer, envPath string, preferEnvFile bool, rawEmail string, yes bool) error {
	email := normalizeEmail(rawEmail)
	if !validEmail(email) {
		return fmt.Errorf("a valid email is required")
	}
	db, err := openUserStore(envPath, preferEnvFile)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, ok, err := db.User(email); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("no account for %s", email)
	}
	if !yes {
		answer := strings.ToLower(strings.TrimSpace(promptLine(output, fmt.Sprintf("remove %s and its sessions? [y/N] ", email))))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(output, "cancelled")
			return nil
		}
	}
	if err := db.DeleteUser(email); err != nil {
		return err
	}
	fmt.Fprintf(output, "removed %s; its claimed keys and history are kept\n", email)
	return nil
}

func runUserList(output io.Writer, envPath string, preferEnvFile bool) error {
	db, err := openUserStore(envPath, preferEnvFile)
	if err != nil {
		return err
	}
	defer db.Close()
	users, err := db.Users()
	if err != nil {
		return err
	}
	if len(users) == 0 {
		fmt.Fprintln(output, "no accounts yet; create one with `orr user add <email>`")
		return nil
	}
	fmt.Fprintf(output, "%-32s %-8s %-7s %-12s %s\n", "EMAIL", "ROLE", "PASSWD", "DEX", "LAST LOGIN")
	for _, user := range users {
		password := "no"
		if user.PasswordHash != "" {
			password = "yes"
		}
		dex := "no"
		if user.ExternalID != "" {
			dex = "yes"
		}
		last := ""
		if !user.LastLoginAt.IsZero() {
			last = user.LastLoginAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(output, "%-32s %-8s %-7s %-12s %s\n", user.Email, user.Role, password, dex, last)
	}
	return nil
}

// openUserStore resolves the configured database and opens it read-write,
// creating and migrating it as `serve` would.
func openUserStore(envPath string, preferEnvFile bool) (*store.Store, error) {
	fileEnv, err := readDotEnv(envPath)
	if err != nil {
		return nil, err
	}
	db, err := store.Open(configuredDatabaseURL(fileEnv, preferEnvFile))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return db, nil
}

// promptNewPassword reads a password, twice when interactive so a typo is
// caught, or once from stdin for scripts and tests.
func promptNewPassword(output io.Writer, fromStdin bool) (string, error) {
	if fromStdin {
		return readLine(os.Stdin)
	}
	fmt.Fprint(output, "enter password for new user: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(output)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	fmt.Fprint(output, "confirm password: ")
	again, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(output)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if string(password) != string(again) {
		return "", fmt.Errorf("passwords do not match")
	}
	return string(password), nil
}

// promptLine asks for one line of plain input (an email, a yes/no answer).
func promptLine(output io.Writer, label string) string {
	fmt.Fprint(output, label)
	line, _ := readLine(os.Stdin)
	return line
}

func readLine(reader io.Reader) (string, error) {
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// validEmail is the same shape check the API enforces: enough to catch a typo,
// not a full parser.
func validEmail(email string) bool {
	return email != "" && strings.Contains(email, "@")
}
