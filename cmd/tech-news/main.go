package main

import (
	"os"

	"github.com/yokkesan/tech-news-kit/internal/news"
)

func main() {
	os.Exit(news.Run(os.Args[1:], os.Stdout, os.Stderr))
}
