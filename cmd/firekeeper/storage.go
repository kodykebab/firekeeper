package main

import (
	"fmt"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/spf13/cobra"
)

func storageCommand() *cobra.Command {
	return &cobra.Command{Use: "storage", Short: "Inspect disks, mounts and space forecasts", Args: arguments(0, 0), RunE: withClient(func(cmd *cobra.Command, c *client, _ []string) error {
		result, err := read(cmd.Context(), c.metrics.ListStorage, &pb.ListStorageRequest{})
		if err != nil {
			return err
		}
		return show(cmd, result, func() {
			if len(result.Nodes) == 0 {
				fmt.Println("No visible nodes.")
			}
			for _, node := range result.Nodes {
				fmt.Printf("%s   Volume directory: %s\n", node.Node, orDash(node.VolumeDirectory))
				if !node.Fresh {
					fmt.Println("No current inventory.")
					continue
				}
				devices := [][]string{{"DISK", "MEDIUM", "STATE", "SIZE"}}
				for _, d := range node.Devices {
					devices = append(devices, []string{d.Name, orDash(d.Medium), orDash(d.State), storageSize(d.CapacityBytes)})
				}
				if len(devices) > 1 {
					table(devices...)
				}
				mounts := [][]string{{"MOUNT", "SOURCE", "TYPE", "ACCESS", "SIZE", "FREE", "GROWTH/DAY", "FULL IN"}}
				for _, m := range node.Mounts {
					access, free, growth, days := "rw", "-", "-", "-"
					if m.ReadOnly {
						access = "ro"
					}
					if m.TotalBytes > 0 {
						free = amount(float64(m.FreeBytes), "bytes")
					}
					if n := m.GetGrowthBytesPerDay(); m.GrowthBytesPerDay != nil {
						growth = amount(float64(n), "bytes")
						if n < 0 {
							growth = "-" + amount(-float64(n), "bytes")
						}
					}
					if m.DaysLeft != nil {
						days = fmt.Sprintf("%d d", m.GetDaysLeft())
					}
					mounts = append(mounts, []string{m.Directory, m.Source, m.Filesystem, access, storageSize(m.TotalBytes), free, growth, days})
				}
				if len(mounts) > 1 {
					table(mounts...)
				} else {
					fmt.Println("No local filesystems reported.")
				}
			}
		})
	})}
}

func storageSize(n int64) string {
	if n <= 0 {
		return "-"
	}
	return amount(float64(n), "bytes")
}
