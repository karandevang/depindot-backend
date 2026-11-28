// Command admin performs operator actions against the DepinDot database.
//
//	go run ./cmd/admin create-customer -name "Acme AI"
//	go run ./cmd/admin add-canary -image dog.jpg -answer "golden retriever"
//	go run ./cmd/admin add-canary -from-task <verified system task id>
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/google/uuid"
	"gorm.io/gorm/logger"

	"github.com/karanhassan/depindot-mvp/admin"
	"github.com/karanhassan/depindot-mvp/config"
	"github.com/karanhassan/depindot-mvp/database"
)

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  admin create-customer -name NAME
  admin add-canary -image FILE -answer LABEL [-model-type TYPE]
  admin add-canary -from-task TASK_ID`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	config.LoadEnv()
	database.Connect()
	database.DB.Logger = logger.Default.LogMode(logger.Silent)
	database.Migrate()

	switch os.Args[1] {
	case "create-customer":
		fs := flag.NewFlagSet("create-customer", flag.ExitOnError)
		name := fs.String("name", "", "customer name")
		fs.Parse(os.Args[2:])
		c, key, err := admin.CreateCustomer(database.DB, *name)
		exitOn(err)
		fmt.Printf("\nCustomer created: %s (%s)\n", c.Name, c.ID)
		fmt.Printf("API key (shown once — store it now):\n\n  %s\n\n", key)
		fmt.Println(`Use it as:  curl -H "Authorization: Bearer <key>" .../api/tasks`)

	case "add-canary":
		fs := flag.NewFlagSet("add-canary", flag.ExitOnError)
		image := fs.String("image", "", "image file with a known label")
		answer := fs.String("answer", "", "the correct label")
		modelType := fs.String("model-type", "image_classification", "task type")
		fromTask := fs.String("from-task", "", "verified system task to copy")
		fs.Parse(os.Args[2:])

		if *fromTask != "" {
			id, err := uuid.Parse(*fromTask)
			exitOn(err)
			c, err := admin.CanaryFromTask(database.DB, id)
			exitOn(err)
			fmt.Printf("Canary %s created from task %s, answer %q\n", c.ID, id, *c.CanaryAnswer)
			return
		}
		data, err := os.ReadFile(*image)
		exitOn(err)
		c, err := admin.AddCanary(database.DB, data, *answer, *modelType)
		exitOn(err)
		fmt.Printf("Canary %s created, answer %q\n", c.ID, *c.CanaryAnswer)

	default:
		usage()
	}
}

func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
