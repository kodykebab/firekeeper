package runtime

import "bytes"

const maximumLastText = 2048

// LastText keeps the end of an output, which explains a failure.
type LastText struct{ bytes.Buffer }

func (l *LastText) Write(content []byte) (int, error) {
	l.Buffer.Write(content)
	l.Next(max(0, l.Len()-maximumLastText))
	return len(content), nil
}
