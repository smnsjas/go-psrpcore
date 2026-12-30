package objects

import "strconv"

// Version represents a .NET version. Set Revision to -1 to omit it.
// To omit Build as well, set both Build and Revision to -1.
// Zero is an explicit component, so the zero value represents 0.0.0.0.
type Version struct {
	Major    int
	Minor    int
	Build    int
	Revision int
}

// String returns the two to four components separated by periods.
func (v Version) String() string {
	var buf [4*20 + 3]byte // Four signed decimal integers and three periods.
	b := strconv.AppendInt(buf[:0], int64(v.Major), 10)
	b = strconv.AppendInt(append(b, '.'), int64(v.Minor), 10)
	if v.Build != -1 || v.Revision != -1 {
		b = strconv.AppendInt(append(b, '.'), int64(v.Build), 10)
	}
	if v.Revision != -1 {
		b = strconv.AppendInt(append(b, '.'), int64(v.Revision), 10)
	}
	return string(b)
}
