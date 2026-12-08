package main

import (
	"fmt"
	"sync"
)

func addOne(a *int, wg *sync.WaitGroup) {
	defer wg.Done()
	*a++
}

func main() {
	a := 10
	var wg sync.WaitGroup

	wg.Add(3)
	go addOne(&a, &wg)
	go addOne(&a, &wg)
	wg.Wait()

	fmt.Println("final a:", a)
}
