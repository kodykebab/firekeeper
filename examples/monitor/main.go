// Command monitor prints the visible workloads for an enrolled Firekeeper device.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/kodykebab/firekeeper/client"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: monitor DEVICE_DIRECTORY")
	}
	c, err := client.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	me, err := c.WhoAmI(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Controller %s\n", me.GetControllerVersion())
	list, err := c.Workloads(ctx, "")
	if err != nil {
		log.Fatal(err)
	}
	for _, w := range list.GetWorkloads() {
		fmt.Printf("%s/%s %s fresh=%t\n", w.GetStack(), w.GetName(), w.GetSummary(), w.GetFresh())
	}
}
