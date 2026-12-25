package utils

import (
	"log"

	"golang.org/x/crypto/bcrypt"
)

func GenerateFromPassword(password []byte) ([]byte, error) {
	hashedPassword, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	if err != nil {
		log.Println("error while generating the hashed password")
		return nil, err
	}
	return hashedPassword, nil
}

func CompareHashAndPassword(hashedPassword, password []byte) error {
	err := bcrypt.CompareHashAndPassword(hashedPassword, password)
	if err != nil {
		log.Println("error while camaring the password: " + err.Error())
		return err
	}
	return nil
}
