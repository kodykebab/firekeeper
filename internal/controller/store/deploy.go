package store

import (
	"time"

	"github.com/kodykebab/firekeeper/internal/model"
)

// keptDeploys is how many images of a workload stay for a rollback.
const keptDeploys = 5

// Deploy is an image that Firekeeper built for a workload.
type Deploy struct {
	Image string
	Actor string
	At    time.Time
}

// SaveDeploy makes the image the newest one of the workload and forgets the oldest ones.
func (t *Tx) SaveDeploy(workloadID, image string) error {
	if _, err := t.tx.Exec("DELETE FROM deploys WHERE workload_id = ? AND image = ?", workloadID, image); err != nil {
		return err
	}
	if _, err := t.tx.Exec("INSERT INTO deploys (workload_id, image, actor, created_at) VALUES (?, ?, ?, ?)", workloadID, image, t.actor, milliseconds(t.now)); err != nil {
		return err
	}
	_, err := t.tx.Exec(`DELETE FROM deploys WHERE workload_id = ? AND sequence NOT IN
		(SELECT sequence FROM deploys WHERE workload_id = ? ORDER BY sequence DESC LIMIT ?)`, workloadID, workloadID, keptDeploys)
	return err
}

// Deploys returns the images of a workload, the newest first.
func (t *Tx) Deploys(workloadID string) ([]Deploy, error) {
	rows, err := t.tx.Query("SELECT image, actor, created_at FROM deploys WHERE workload_id = ? ORDER BY sequence DESC", workloadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deploys []Deploy
	for rows.Next() {
		var deploy Deploy
		var createdAt int64
		if err := rows.Scan(&deploy.Image, &deploy.Actor, &createdAt); err != nil {
			return nil, err
		}
		deploy.At = timeOf(createdAt)
		deploys = append(deploys, deploy)
	}
	return deploys, rows.Err()
}

// NeededImages returns the digests that a rollback or a saved generation can use.
func (t *Tx) NeededImages() ([]string, error) {
	workloads, err := t.Workloads("")
	if err != nil {
		return nil, err
	}
	var digests []string
	for _, workload := range workloads {
		if workload.Intent.Container == nil || workload.Intent.Container.Build == nil {
			continue
		}
		deploys, err := t.Deploys(workload.Intent.WorkloadID)
		if err != nil {
			return nil, err
		}
		for _, deploy := range append(deploys, Deploy{Image: workload.Intent.Container.Image}) {
			if digest := model.ImageDigest(deploy.Image); digest != "" {
				digests = append(digests, digest)
			}
		}
	}
	return digests, nil
}
