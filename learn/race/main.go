package main

import (
	"fmt"
	"sync"
)

func addCounter(counter *int, wg *sync.WaitGroup, mu *sync.Mutex) {
	defer wg.Done()
	mu.Lock()
	defer mu.Unlock()
	*counter++
}

func main() {
	counter := 0

	var wg sync.WaitGroup
	var mu sync.Mutex
	wg.Add(1000)
	for i := 0; i < 1000; i++ {
		go addCounter(&counter, &wg, &mu)
	}
	wg.Wait()

	fmt.Println("final a:", counter)
}
