package main

import (
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func printEvent(event *pb.Event) {
	if isTerminal {
		fmt.Print(eventText(event, terminalWidth()))
		return
	}
	fmt.Printf("%s  %-7s  %-20s  %s: %s (%s)\n", localTime(event.GetTime()), event.GetSeverity(), event.GetKind(), eventPlace(event), event.GetMessage(), event.GetActor())
}

func eventText(event *pb.Event, width int) string {
	as := severityTones[event.GetSeverity()]
	start := paint(faint, localTime(event.GetTime())) + "  " + paint(as, symbols[as]) + " "
	return hanging(start, strings.TrimSpace(eventPlace(event))+": "+event.GetMessage()+paint(faint, " ("+event.GetActor()+")"), width)
}

func eventPlace(event *pb.Event) string {
	place := event.GetNode()
	if event.GetStack() != "" {
		place += " " + event.GetStack()
	}
	if event.GetWorkload() != "" {
		place += "/" + event.GetWorkload()
	}
	return place
}

func eventsCommand() *cobra.Command {
	var follow bool
	var limit int32
	command := &cobra.Command{
		Use: "events", Short: "Show the activity log", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.events.List, &pb.EventServiceListRequest{Page: &pb.Page{Limit: limit}})
			if err != nil {
				return err
			}
			if err := show(command, response, func() {
				for index := range response.GetEvents() {
					printEvent(response.GetEvents()[len(response.GetEvents())-1-index])
				}
			}); err != nil || !follow {
				return err
			}
			request := &pb.WatchRequest{}
			if len(response.GetEvents()) > 0 {
				request.After = response.GetEvents()[0].GetId()
			}
			stream, err := c.events.Watch(command.Context(), connect.NewRequest(request))
			if err != nil {
				return err
			}
			defer stream.Close()
			for stream.Receive() {
				if event := stream.Msg().GetEvent(); event != nil {
					if err := show(command, event, func() { printEvent(event) }); err != nil {
						return err
					}
				}
			}
			if command.Context().Err() != nil {
				return nil
			}
			return stream.Err()
		}),
	}
	command.Flags().BoolVarP(&follow, "follow", "f", false, "wait for new events")
	command.Flags().Int32VarP(&limit, "limit", "n", 50, "number of past events")
	return command
}

func jobCommand() *cobra.Command {
	var pending bool
	command := &cobra.Command{
		Use: "job [ID]", Short: "Show one job, or the last jobs", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if len(given) == 0 {
				response, err := read(command.Context(), c.jobs.List, &pb.JobServiceListRequest{Page: &pb.Page{Limit: 20}, UnfinishedOnly: pending})
				if err != nil {
					return err
				}
				return show(command, response, func() { printJobs(response.GetJobs()) })
			}
			if pending {
				return fmt.Errorf("use --unfinished without a job id")
			}
			response, err := read(command.Context(), c.jobs.Get, &pb.JobServiceGetRequest{Id: given[0]})
			if err != nil {
				return err
			}
			return show(command, response, func() { printJobs([]*pb.Job{response.GetJob()}) })
		}),
	}
	command.Flags().BoolVar(&pending, "unfinished", false, "Only list the newest 20 unfinished jobs")
	return command
}

func printJobs(jobs []*pb.Job) {
	rows := [][]string{{"JOB", "KIND", "WORKLOAD", "STATE", "CREATED", "BY", "REASON"}}
	for _, job := range jobs {
		created, why := localTime(job.GetCreatedAt()), job.GetReason()+" "+job.GetDetail()
		if isTerminal {
			created, why = short(time.Since(job.GetCreatedAt().AsTime()))+" ago", sentence(job.GetReason(), job.GetDetail())
		}
		rows = append(rows, []string{
			job.GetId(), job.GetKind(), job.GetStack() + "/" + job.GetWorkload(), mark(jobTones[job.GetState()], word(job.GetState(), "JOB_STATE_")),
			created, job.GetActor(), why,
		})
	}
	table(rows...)
}
