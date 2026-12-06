package conformance

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// OracleSource is the Scala driver that records the corpus.
//
//go:embed oracle/oracle.scala
var OracleSource string

// OracleVersion names the upstream artifact the driver depends on.
const OracleVersion = "io.7mind.izumi:distage-core_2.13:1.2.25"

// OracleDigest identifies the driver a corpus was recorded with.
func OracleDigest() string {
	sum := sha256.Sum256([]byte(OracleSource))
	return hex.EncodeToString(sum[:])
}
