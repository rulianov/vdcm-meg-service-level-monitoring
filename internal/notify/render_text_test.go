package notify

import "testing"

func TestGoldenText(t *testing.T) {
	for name, p := range goldenPayloads() {
		golden(t, name+".txt", goldenMessage(name, p).Text())
	}
}
