package serialization

import (
	"errors"
	"math"
)

// CLIXML namespace and version.
const (
	CLIXMLNamespace = "http://schemas.microsoft.com/powershell/2004/04"
	CLIXMLVersion   = "1.1.0.1"
)

// Common CLIXML type names
const (
	typeNameHashtable      = "System.Collections.Hashtable"
	typeNameObject         = "System.Object"
	typeNameArray          = "System.Array"
	typeNameProgressRecord = "System.Management.Automation.ProgressRecord"
)

// CLIXML element and attribute names
const (
	elemLST         = "LST" // List/Array element
	elemDCT         = "DCT" // Dictionary element
	elemEnumerable  = "IE"
	elemQueue       = "QUE"
	elemStack       = "STK"
	elemMemberSet   = "MS"
	elemProperties  = "Props"
	elemUInt32      = "U32"
	elemUInt64      = "U64"
	elemVersion     = "Version"
	elemScriptBlock = "SBK"
	elemURI         = "URI"
	elemXMLDocument = "XD"
	elemTypeNameRef = "TNRef"
	attrRefID       = "RefId" // Reference ID attribute
)

const (
	// DefaultMaxRecursionDepth bounds nested values, including the root and leaf.
	// A collection and its surrounding Obj count as a single value.
	DefaultMaxRecursionDepth = 100
)

var (
	// ErrUnsupportedType is returned for unsupported types.
	ErrUnsupportedType = errors.New("unsupported type")
	// ErrInvalidCLIXML is returned for malformed CLIXML.
	ErrInvalidCLIXML = errors.New("invalid CLIXML")
	// ErrMaxRecursionDepth is returned when recursion depth limit is exceeded.
	ErrMaxRecursionDepth = errors.New("maximum recursion depth exceeded")
)

// EncryptionProvider defines the interface for encrypting and decrypting sensitive data.
type EncryptionProvider interface {
	Encrypt(data []byte) ([]byte, error)
	Decrypt(data []byte) ([]byte, error)
}

// safeInt32 safely converts an int to int32, capping at bounds to prevent overflow.
func safeInt32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}
