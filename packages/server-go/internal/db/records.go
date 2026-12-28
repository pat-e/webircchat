package db

import (
	"database/sql"

	"webircchat/internal/models"
)

const transferColumns = "id,networkId,channel,bot,packNumber,filename,totalBytes,receivedBytes,autoResume,status,mode,queuePosition,statusMessage,error,localPath,incompletePath,speedBps,etaSeconds,retries,createdAt,updatedAt,completedAt,fileComplete"

func readTransfer(r scanner) (models.Transfer, error) {
	var v models.Transfer
	err := r.Scan(&v.ID, &v.NetworkID, &v.Channel, &v.Bot, &v.PackNumber, &v.Filename,
		&v.TotalBytes, &v.ReceivedBytes, &v.AutoResume, &v.Status, &v.Mode, &v.QueuePosition,
		&v.StatusMessage, &v.Error, &v.LocalPath, &v.IncompletePath, &v.SpeedBps, &v.ETASeconds,
		&v.Retries, &v.CreatedAt, &v.UpdatedAt, &v.CompletedAt, &v.FileComplete)
	return v, err
}

func (d *DB) Transfers() ([]models.Transfer, error) {
	return list(d.reader, readTransfer, `SELECT id,networkId,channel,bot,CAST(packNumber AS INTEGER),filename,
 CAST(totalBytes AS INTEGER),CAST(receivedBytes AS INTEGER),autoResume,status,mode,
 CAST(queuePosition AS INTEGER),statusMessage,error,localPath,incompletePath,speedBps,etaSeconds,retries,
 CAST(createdAt AS INTEGER),CAST(updatedAt AS INTEGER),CAST(completedAt AS INTEGER),COALESCE(fileComplete,0)
 FROM xdcc_transfers ORDER BY createdAt,rowid`)
}

var saveTransfer = upsert("xdcc_transfers", transferColumns)

func (d *DB) SaveTransfer(v models.Transfer) error {
	_, err := d.sql.Exec(saveTransfer, v.ID, v.NetworkID, v.Channel, v.Bot,
		v.PackNumber, v.Filename, v.TotalBytes, v.ReceivedBytes, v.AutoResume, v.Status,
		v.Mode, v.QueuePosition, v.StatusMessage, v.Error, v.LocalPath, v.IncompletePath,
		v.SpeedBps, v.ETASeconds, v.Retries, v.CreatedAt, v.UpdatedAt, v.CompletedAt, v.FileComplete)
	return err
}

const alertColumns = "id,key,category,networkId,networkName,target,title,message,status,resolutionNote,count,createdAt,updatedAt,resolvedAt"

func readAlert(r scanner) (models.Alert, error) {
	var v models.Alert
	err := r.Scan(&v.ID, &v.Key, &v.Category, &v.NetworkID, &v.NetworkName, &v.Target,
		&v.Title, &v.Message, &v.Status, &v.ResolutionNote, &v.Count, &v.CreatedAt,
		&v.UpdatedAt, &v.ResolvedAt)
	return v, err
}

func (d *DB) Alerts() ([]models.Alert, error) {
	return list(d.reader, readAlert, "SELECT "+alertColumns+" FROM alerts ORDER BY updatedAt DESC,rowid DESC")
}

func (d *DB) SaveAlert(v models.Alert) error {
	_, err := d.sql.Exec("INSERT OR REPLACE INTO alerts ("+alertColumns+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)", v.ID, v.Key, v.Category, v.NetworkID,
		v.NetworkName, v.Target, v.Title, v.Message, v.Status, v.ResolutionNote,
		v.Count, v.CreatedAt, v.UpdatedAt, v.ResolvedAt)
	return err
}

func (d *DB) DeleteTransfer(id string) error {
	_, err := d.sql.Exec("DELETE FROM xdcc_transfers WHERE id=?", id)
	return err
}

func (d *DB) ActiveAlerts() ([]models.Alert, error) {
	return list(d.reader, readAlert, "SELECT "+alertColumns+" FROM alerts WHERE status='active'")
}

func (d *DB) DeleteAlerts(ids []string) error {
	return d.transaction(func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec("DELETE FROM alerts WHERE id=?", id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *DB) PruneAlerts() (int64, error) {
	res, err := d.sql.Exec("DELETE FROM alerts WHERE rowid IN (SELECT rowid FROM alerts ORDER BY updatedAt DESC,rowid DESC LIMIT -1 OFFSET 500)")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// QueueSaved reports whether downloads-queue.yml has ever been written. Until
// then a missing file means an upgrade, and afterwards that the user removed it.
func (d *DB) QueueSaved() (bool, error) {
	var version int
	err := d.reader.QueryRow("PRAGMA user_version").Scan(&version)
	return version != 0, err
}

func (d *DB) MarkQueueSaved() error {
	_, err := d.sql.Exec("PRAGMA user_version = 1")
	return err
}
