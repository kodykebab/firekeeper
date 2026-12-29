package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// show prints the message as JSON when the user asked for it. Otherwise it runs print.
func show(command *cobra.Command, message proto.Message, print func()) error {
	if asJSON, _ := command.Flags().GetBool("json"); !asJSON {
		print()
		return nil
	}
	content, err := protojson.MarshalOptions{Multiline: true, EmitUnpopulated: true}.Marshal(message)
	if err != nil {
		return err
	}
	fmt.Println(string(content))
	return nil
}

// table prints rows in columns. The first row is the header.
func table(rows ...[]string) {
	writer := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		fmt.Fprintln(writer, strings.TrimRight(strings.Join(row, "\t"), "\t"))
	}
	writer.Flush()
}

// word turns an enum value such as SUMMARY_NOT_IN_MANIFEST into "not in manifest".
func word(value fmt.Stringer, prefix string) string {
	name := strings.TrimPrefix(value.String(), prefix)
	if name == "UNSPECIFIED" {
		return "-"
	}
	return strings.ToLower(strings.ReplaceAll(name, "_", " "))
}

func age(value *durationpb.Duration) string {
	if value == nil {
		return "never"
	}
	return short(value.AsDuration())
}

func short(duration time.Duration) string {
	switch {
	case duration < time.Minute:
		return fmt.Sprintf("%ds", int(duration.Seconds()))
	case duration < time.Hour:
		return fmt.Sprintf("%dm", int(duration.Minutes()))
	case duration < 48*time.Hour:
		return fmt.Sprintf("%dh", int(duration.Hours()))
	}
	return fmt.Sprintf("%dd", int(duration.Hours()/24))
}

func localTime(value *timestamppb.Timestamp) string {
	if value == nil {
		return "-"
	}
	return value.AsTime().Local().Format("2006-01-02 15:04:05")
}

// state never shows an old observation as if it were current.
func state(workload *pb.Workload) string {
	text := word(workload.GetSummary(), "SUMMARY_")
	if !workload.GetFresh() && workload.GetStatus() != nil {
		text += fmt.Sprintf(" (was %s %s ago)", word(workload.GetStatus().GetState(), "OBSERVED_STATE_"), age(workload.GetAge()))
	}
	return text
}

func reason(workload *pb.Workload) string {
	status := workload.GetStatus()
	if workload.GetSecretChanged() && status.GetReason() == "" {
		return "a secret changed, restart needed"
	}
	if workload.GetSummary() == pb.Summary_SUMMARY_FAILED {
		return status.GetTask().GetLast().GetProblem()
	}
	if !workload.GetFresh() || status.GetReason() == "" {
		return ""
	}
	if status.GetDetail() == "" {
		return status.GetReason()
	}
	return status.GetReason() + ": " + status.GetDetail()
}

// confirm asks the user, or fails when nobody can answer.
func confirm(ctx context.Context, question string, yes bool) error {
	if yes {
		return nil
	}
	if !hasTerminal() {
		return usageError("the command needs a confirmation. Add --yes")
	}
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	answer, _ := interruptible(ctx, func() (string, error) { return bufio.NewReader(os.Stdin).ReadString('\n') })
	if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
		return usageError("nothing changed")
	}
	return nil
}

// interruptible lets Ctrl-C end the wait for an input. The reader itself stays until the process ends.
func interruptible[T any](ctx context.Context, read func() (T, error)) (value T, err error) {
	type input struct {
		value T
		err   error
	}
	received := make(chan input, 1)
	go func() {
		value, err := read()
		received <- input{value, err}
	}()
	select {
	case given := <-received:
		return given.value, given.err
	case <-ctx.Done():
		return value, exitError{code: 130} // what a shell reports after Ctrl-C
	}
}

func hasTerminal() bool {
	information, err := os.Stdin.Stat()
	return err == nil && information.Mode()&os.ModeCharDevice != 0
}
