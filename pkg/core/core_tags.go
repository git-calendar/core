package core

import (
	"errors"
	"fmt"
	"github.com/git-calendar/core/pkg/errcode"
	"os"
	"slices"
	"time"
	"uuid"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// CreateTag saves one tag into a calendar repository.
func (c *Core) CreateTag(calendar string, tag Tag) (*Tag, error) {
	if err := tag.Validate(); err != nil {
		return nil, fmt.Errorf("invalid tag: %w", err)
	}

	cal, wt, err := c.tagWorktree(calendar)
	if err != nil {
		return nil, err
	}

	if slices.ContainsFunc(cal.Tags, func(t Tag) bool {
		return t.ID == tag.ID
	}) {
		return nil, errcode.Wrap(errcode.TagExists, fmt.Errorf("tag already exists"))
	}

	gitPath := tag.getPath()
	if err := writeTagFile(wt, cal.EncryptionKey, tag); err != nil {
		return nil, err
	}
	if _, err := wt.Add(gitPath); err != nil {
		return nil, fmt.Errorf("failed to git add %q: %w", gitPath, err)
	}

	cal.Tags = append(cal.Tags, tag)

	return &tag, commitWorktree(wt, fmt.Sprintf("Created tag %s", tag.ID))
}

// UpdateTag replaces a tag with the same ID.
func (c *Core) UpdateTag(calendar string, tag Tag) (*Tag, error) {
	if err := tag.Validate(); err != nil {
		return nil, fmt.Errorf("invalid tag: %w", err)
	}

	cal, wt, err := c.tagWorktree(calendar)
	if err != nil {
		return nil, err
	}

	index := slices.IndexFunc(cal.Tags, func(t Tag) bool {
		return t.ID == tag.ID
	})
	if index == -1 {
		return nil, errcode.Wrap(errcode.TagNotFound, errors.New("tag with this id does not exist"))
	}

	gitPath := tag.getPath()
	if err := writeTagFile(wt, cal.EncryptionKey, tag); err != nil {
		return nil, err
	}
	if _, err := wt.Add(gitPath); err != nil {
		return nil, fmt.Errorf("failed to git add %q: %w", gitPath, err)
	}

	cal.Tags[index] = tag // replace

	return &tag, commitWorktree(wt, fmt.Sprintf("Updated tag %s", tag.ID))
}

// RemoveTag deletes a tag from the calendar repository. Events with this tag are
// deleted when deleteEvents is set, otherwise they are moved to the moveTo tag (nil = untagged).
func (c *Core) RemoveTag(calendar string, id uuid.UUID, deleteEvents bool, moveTo *uuid.UUID) error {
	if id == uuid.Nil() {
		return errors.New("invalid tag id")
	}

	cal, wt, err := c.tagWorktree(calendar)
	if err != nil {
		return err
	}

	if !deleteEvents && moveTo != nil {
		if *moveTo == id || !slices.ContainsFunc(cal.Tags, func(t Tag) bool { return t.ID == *moveTo }) {
			return errcode.Wrap(errcode.TagNotFound, errors.New("invalid target tag"))
		}
	}

	var affected []*Event
	for _, event := range c.events {
		if event != nil && event.Calendar == calendar && event.TagID != nil && *event.TagID == id {
			affected = append(affected, event)
		}
	}

	for _, event := range affected {
		if deleteEvents {
			if err := c.RemoveEvent(*event); err != nil {
				return fmt.Errorf("failed to remove event %s: %w", event.ID, err)
			}
			continue
		}

		updated := *event
		updated.TagID = moveTo
		if err := c.saveAndCommitEvent(&updated, fmt.Sprintf("Moved event %s from tag %s", event.ID, id)); err != nil {
			return fmt.Errorf("failed to retag event %s: %w", event.ID, err)
		}
		*event = updated
	}

	gitPath := Tag{ID: id}.getPath()
	if _, err := wt.Remove(gitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to git remove %q: %w", gitPath, err)
	}

	cal.Tags = slices.DeleteFunc(cal.Tags, func(tag Tag) bool {
		return tag.ID == id
	})

	return commitWorktree(wt, fmt.Sprintf("Deleted tag %s", id))
}

// ------------------------------------------------ Helpers -------------------------------------------------

func (c *Core) tagWorktree(calendar string) (*Calendar, *gogit.Worktree, error) {
	cal := c.calendars[calendar]
	if cal == nil {
		return nil, nil, fmt.Errorf("invalid calendar %q", calendar)
	}
	if cal.repository == nil {
		return nil, nil, fmt.Errorf("invalid calendar %q: no repository", calendar)
	}
	if cal.Readonly {
		return nil, nil, errcode.Wrap(errcode.ReadOnly, fmt.Errorf("calendar %q is read-only", calendar))
	}

	wt, err := cal.repository.Worktree()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get worktree: %w", err)
	}

	return cal, wt, nil
}

func writeTagFile(wt *gogit.Worktree, key []byte, tag Tag) error {
	tag.UpdatedAt = time.Now() // force new time

	if err := wt.Filesystem.MkdirAll(TagsDirName, 0o755); err != nil {
		return fmt.Errorf("failed to create tags dir %q: %w", TagsDirName, err)
	}

	gitPath := tag.getPath()
	file, err := wt.Filesystem.Create(gitPath)
	if err != nil {
		return fmt.Errorf("failed to create tag %q: %w", gitPath, err)
	}
	defer file.Close()

	if err := tag.WriteToFile(file, key); err != nil {
		return fmt.Errorf("failed to write tag %q: %w", gitPath, err)
	}

	return nil
}

func commitWorktree(wt *gogit.Worktree, message string) error {
	_, err := wt.Commit(message, &gogit.CommitOptions{
		Author: &object.Signature{
			Name:  GitAuthorName,
			Email: "",
			When:  time.Now(),
		},
	})
	if err != nil && !errors.Is(err, gogit.ErrEmptyCommit) {
		return fmt.Errorf("failed to git commit: %w", err)
	}

	return nil
}
