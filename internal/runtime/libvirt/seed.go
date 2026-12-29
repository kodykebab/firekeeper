package libvirt

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"unicode/utf16"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// seedLabel is the name by which cloud-init finds its data.
const seedLabel = "cidata"

const sectorBytes = 2048

// seed returns a CD image that tells cloud-init about the first user of a VM. JSON is also YAML.
func seed(request runtime.VMRequest) ([]byte, error) {
	name := request.Intent.Name
	meta, err := json.Marshal(map[string]string{"instance-id": request.Intent.WorkloadID, "local-hostname": name})
	if err != nil {
		return nil, err
	}
	user, err := json.Marshal(map[string]any{
		"hostname": name, "ssh_pwauth": false,
		// cloud-init writes the network and the user only once. A loss of power must not take them from the memory of the guest.
		"bootcmd": []string{"sync"}, "runcmd": []string{"sync"},
		"users": []map[string]any{{
			"name": request.Intent.SSH.User, "shell": "/bin/bash", "lock_passwd": true,
			"sudo": "ALL=(ALL) NOPASSWD:ALL", "ssh_authorized_keys": request.Intent.VM.New.Keys,
		}},
	})
	if err != nil {
		return nil, err
	}
	return compactDisc([]discFile{
		{"meta-data", "META_DAT.;1", meta},
		{"user-data", "USER_DAT.;1", append([]byte("#cloud-config\n"), user...)},
	}), nil
}

// discFile has its real name and the short one for readers that know only ISO 9660.
type discFile struct {
	name, short string
	content     []byte
}

// compactDisc returns an ISO 9660 image with the Joliet extension, which keeps the real names. The files must be in the
// order of their names.
func compactDisc(files []discFile) []byte {
	const primary, joliet, end, primaryTable, jolietTable, primaryRoot, jolietRoot, content = 16, 17, 18, 19, 21, 23, 24, 25
	image := make([]byte, content*sectorBytes)
	starts := make([]uint32, len(files))
	for index, file := range files {
		starts[index] = uint32(len(image) / sectorBytes)
		image = append(image, file.content...)
		image = append(image, make([]byte, -len(image)&(sectorBytes-1))...)
	}
	sector := func(number int) []byte { return image[number*sectorBytes : (number+1)*sectorBytes] }
	for _, volume := range []struct {
		descriptor, table, root int
		kind                    byte
		text                    func(string) []byte
		name                    func(discFile) []byte
	}{
		{primary, primaryTable, primaryRoot, 1, func(text string) []byte { return []byte(text) }, func(file discFile) []byte { return []byte(file.short) }},
		{joliet, jolietTable, jolietRoot, 2, wide, func(file discFile) []byte { return wide(file.name + ";1") }},
	} {
		descriptor := sector(volume.descriptor)
		copy(descriptor, []byte{volume.kind, 'C', 'D', '0', '0', '1', 1})
		copy(descriptor[8:72], bytes.Repeat(volume.text(" "), 64)) // the names of the system and the volume
		copy(descriptor[40:72], volume.text(seedLabel))
		both32(descriptor[80:], uint32(len(image)/sectorBytes))
		if volume.kind == 2 {
			copy(descriptor[88:], "%/E") // the names are UTF-16
		}
		both16(descriptor[120:], 1)
		both16(descriptor[124:], 1)
		both16(descriptor[128:], sectorBytes)
		both32(descriptor[132:], 10) // the length of a table with only the root
		binary.LittleEndian.PutUint32(descriptor[140:], uint32(volume.table))
		binary.BigEndian.PutUint32(descriptor[148:], uint32(volume.table+1))
		copy(descriptor[156:], entry([]byte{0}, uint32(volume.root), sectorBytes, true))
		copy(descriptor[190:813], bytes.Repeat(volume.text(" "), 623)[:623])
		for _, at := range []int{813, 830, 847, 864} {
			copy(descriptor[at:], "0000000000000000\x00") // no date
		}
		descriptor[881] = 1

		little, big := sector(volume.table), sector(volume.table+1)
		little[0], big[0], little[6], big[7] = 1, 1, 1, 1
		binary.LittleEndian.PutUint32(little[2:], uint32(volume.root))
		binary.BigEndian.PutUint32(big[2:], uint32(volume.root))

		directory := append(entry([]byte{0}, uint32(volume.root), sectorBytes, true), entry([]byte{1}, uint32(volume.root), sectorBytes, true)...)
		for index, file := range files {
			directory = append(directory, entry(volume.name(file), starts[index], uint32(len(file.content)), false)...)
		}
		copy(sector(volume.root), directory)
	}
	copy(sector(end), []byte{255, 'C', 'D', '0', '0', '1', 1})
	return image
}

// entry returns one record of a directory.
func entry(name []byte, start, length uint32, directory bool) []byte {
	record := make([]byte, 33+len(name)+(len(name)+1)%2)
	record[0] = byte(len(record))
	both32(record[2:], start)
	both32(record[10:], length)
	copy(record[18:], []byte{100, 1, 1}) // the date 2000-01-01
	if directory {
		record[25] = 2
	}
	both16(record[28:], 1)
	record[32] = byte(len(name))
	copy(record[33:], name)
	return record
}

func both16(target []byte, value uint16) {
	binary.LittleEndian.PutUint16(target, value)
	binary.BigEndian.PutUint16(target[2:], value)
}

func both32(target []byte, value uint32) {
	binary.LittleEndian.PutUint32(target, value)
	binary.BigEndian.PutUint32(target[4:], value)
}

func wide(text string) []byte {
	var encoded []byte
	for _, unit := range utf16.Encode([]rune(strings.ToValidUTF8(text, ""))) {
		encoded = binary.BigEndian.AppendUint16(encoded, unit)
	}
	return encoded
}
