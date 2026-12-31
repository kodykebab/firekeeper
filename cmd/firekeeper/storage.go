package main

import (
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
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
				if len(node.Locations) > 0 {
					locations := [][]string{{"LOCATION", "CLASS", "DIRECTORY", "MOUNT", "FREE"}}
					for _, loc := range node.Locations {
						free := "-"
						for _, m := range node.Mounts {
							if loc.Mount == m.Directory && m.TotalBytes > 0 {
								free = storageAmount(&m.FreeBytes)
								if m.ReadOnly {
									free = "read-only"
								} else if m.DaysLeft != nil && m.GetDaysLeft() <= 7 {
									free += " (consider another disk)"
								}
							}
						}
						locations = append(locations, []string{loc.Name, orDash(loc.StorageClass), loc.Directory, orDash(loc.Mount), free})
					}
					table(locations...)
				}
				showVolumes(node)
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
					growth = storageAmount(m.GrowthBytesPerDay)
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

func storageAmount(n *int64) string {
	if n == nil {
		return "-"
	}
	if *n < 0 {
		return "-" + amount(-float64(*n), "bytes")
	}
	return amount(float64(*n), "bytes")
}

func showVolumes(node *pb.NodeStorage) {
	if node.TruncatedDirectories {
		fmt.Println("Only the first 128 managed directories have usage readings.")
	}
	if len(node.Totals) > 0 {
		totals := [][]string{{"STACK", "APP", "ALLOCATED"}}
		for _, t := range node.Totals {
			size := storageAmount(&t.AllocatedBytes)
			if t.Incomplete {
				if t.AllocatedBytes == 0 {
					size = "unknown"
				} else {
					size = "at least " + size
				}
			}
			totals = append(totals, []string{t.Stack, orDash(t.Workload), size})
		}
		table(totals...)
	}
	if len(node.Volumes) == 0 {
		return
	}
	rows := [][]string{{"VOLUME", "LOCATION", "ORIGIN", "ALLOCATED", "MEASURED", "GROWTH/DAY", "BACKUP", "PROTECTION"}}
	for _, v := range node.Volumes {
		status := v.Protection
		if v.SameFilesystem {
			status += " (same filesystem)"
		} else if v.SameHost {
			status += " (same host)"
		}
		rows = append(rows, []string{v.Stack + "/" + v.Volume, v.Directory, v.Origin, storageAmount(v.AllocatedBytes), localTime(v.MeasuredAt), storageAmount(v.GrowthBytesPerDay), orDash(v.Target), orDash(status)})
	}
	table(rows...)
}
