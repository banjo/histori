package config

import "fmt"

// SetHostTags writes [host] tags into the config file at path, creating
// the file if needed. The rest of the file (comments, order, other keys)
// is kept as is: only the tags line is replaced or added. The result is
// decoded again and must hold exactly tags, or nothing is written.
func SetHostTags(path string, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	_, err := EditFile(path, []Change{hostTagsChange(tags)}, nil)
	return err
}

func hostTagsChange(tags []string) Change {
	return Change{Table: []string{"host"}, Key: "tags", Value: tags}
}

// setHostTagsText returns src with [host] tags set to tags.
func setHostTagsText(src string, tags []string) (string, error) {
	out, err := EditText(src, []Change{hostTagsChange(tags)})
	if err != nil {
		return "", fmt.Errorf("cannot update [host] tags automatically (%w)", err)
	}
	return out, nil
}
