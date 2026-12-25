package auth

import "errors"

// IsTaken: the database refused the account because its username or email is in
// use, or the username names the private Drive folder of another account, even
// a deleted one (migration 0045).
func IsTaken(err error) bool {
	var coded interface{ SQLState() string }
	return errors.As(err, &coded) && coded.SQLState() == "23505"
}
