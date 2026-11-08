package bench

type Node struct {
	Value int
	Next  *Node
}

func Sum(n *Node) int {
	total := 0
	cur := n
	for {
		total += cur.Value
		cur = cur.Next
		if cur == nil {
			break
		}
	}
	return total
}
