package password

import (
	"crypto/rand"
	"log"
	"math/big"
	"strings"
)

func Generate(length int) string {
	lowerCase := "abcdefghijklmnopqrstuvwxyz"
	upperCase := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	numbers := "0123456789"
	special := "!@#$%^&*()_+{}|:<>?-=[]\\;',./"
	all := lowerCase + upperCase + numbers + special
	lenAll := big.NewInt(int64(len(all)))

	sb := strings.Builder{}

	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, lenAll)
		if err != nil {
			log.Fatalf("Error generating a random password: %v", err)
		}
		sb.WriteByte(all[n.Int64()])
	}

	return sb.String()
}
