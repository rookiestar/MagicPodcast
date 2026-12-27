package workflow

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"
	"magicpodcast/internal/notifier"
	"magicpodcast/internal/services"

	"github.com/stretchr/testify/require"
)

// A report is published before SMTP. An interruption or stale executor must
// not turn an unknown acknowledgement into either proof of receipt or a resend.
func TestPublishedReportMailReceipt(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  models.MailStatus
	}{
		{"250 queued", models.MailAccepted},
		{"552 message too large", models.MailRejected},
		{"", models.MailUnconfirmed},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			f := newLateArrivalFixture(t)
			pool, err := f.db.DB()
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			job, x := seedLLMJob(t, f.db, true)
			replay := *job
			summary := &stubSummarizer{}
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			defer ln.Close()
			require.NoError(t, ln.SetDeadline(time.Now().Add(6*time.Second)))
			result := make(chan error, 1)
			go func() {
				result <- simulateReportReply(ln, tc.reply, func() error {
					var committed models.Job
					if err := f.db.First(&committed, job.ID).Error; err != nil {
						return err
					}
					if committed.Status != models.JobStatusCompleted || committed.Timing == nil || committed.Timing.MailStatus != models.MailUnconfirmed {
						return fmt.Errorf("expected a published report with an unconfirmed receipt")
					}
					settled, _, err := SettleInterruptedJobs(f.db)
					if err != nil {
						return err
					}
					if settled != 0 {
						return errors.New("recovery reclaimed a published report")
					}
					return nil
				})
			}()
			sender := notifier.NewEmailNotifier(&config.EmailConfig{Enabled: true, SMTPHost: "127.0.0.1", SMTPPort: ln.Addr().(*net.TCPAddr).Port, From: "from@sample.invalid", To: "to@sample.invalid"})
			executor := NewExecutor(f.db, nil, sender, summary)
			executor.finalizeJob(t.Context(), job, []*models.JobExecution{x}, nil)
			require.NoError(t, <-result)
			require.NoError(t, ln.SetDeadline(time.Now().Add(time.Second)))
			executor.finalizeJob(t.Context(), &replay, []*models.JobExecution{x}, nil)
			var final models.Job
			require.NoError(t, f.db.First(&final, job.ID).Error)
			require.Equal(t, models.JobStatusCompleted, final.Status)
			require.NotNil(t, final.Timing)
			require.Equal(t, tc.want, final.Timing.MailStatus)
			require.NotNil(t, final.Timing.Mail)
			require.Equal(t, 1, summary.calls)
			require.Len(t, f.inclusionRows(t), 1)
			var report models.Report
			require.NoError(t, f.db.First(&report, "job_id=?", job.ID).Error)
			view, err := services.NewHomepageReportService(f.db).GetPublishedReport(report.ID)
			require.NoError(t, err)
			require.Len(t, view.Episodes, 1)
			require.NoError(t, ln.SetDeadline(time.Now().Add(30*time.Millisecond)))
			conn, err := ln.Accept()
			if err == nil {
				conn.Close()
				t.Fatal("duplicate email connection")
			}
			var timed net.Error
			require.ErrorAs(t, err, &timed)
			require.True(t, timed.Timeout())
		})
	}
}

func TestReportMailDisabledOrConnectionUnavailable(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.SetDeadline(time.Now().Add(6*time.Second)))
	port := ln.Addr().(*net.TCPAddr).Port
	// Drop the connection before the greeting. No DATA can have been submitted.
	stopped := make(chan error, 1)
	go func() {
		c, e := ln.Accept()
		if e == nil {
			e = c.Close()
		}
		stopped <- e
	}()
	for _, enabled := range []bool{true, false} {
		f := newLateArrivalFixture(t)
		job, exec := seedLLMJob(t, f.db, true)
		sender := notifier.NewEmailNotifier(&config.EmailConfig{Enabled: enabled, SMTPHost: "127.0.0.1", SMTPPort: port, From: "from@sample.invalid", To: "to@sample.invalid"})
		executor := NewExecutor(f.db, nil, sender, &stubSummarizer{})
		executor.finalizeJob(t.Context(), job, []*models.JobExecution{exec}, nil)
		var got models.Job
		require.NoError(t, f.db.First(&got, job.ID).Error)
		require.Equal(t, models.JobStatusCompleted, got.Status)
		require.Len(t, f.inclusionRows(t), 1)
		require.NotNil(t, got.Timing)
		if enabled {
			require.NoError(t, <-stopped)
			require.Equal(t, models.MailNotSent, got.Timing.MailStatus)
		} else {
			require.Empty(t, got.Timing.MailStatus)
			require.Nil(t, got.Timing.Mail)
		}
	}
}

func simulateReportReply(ln net.Listener, reply string, beforeReply func() error) error {
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	smtp := textproto.NewConn(c)
	if err := smtp.PrintfLine("220 localhost"); err != nil {
		return err
	}
	for {
		line, err := smtp.ReadLine()
		if err != nil {
			return err
		}
		verb, _, _ := strings.Cut(line, " ")
		switch verb {
		case "EHLO", "HELO", "MAIL", "RCPT":
			if err := smtp.PrintfLine("250 OK"); err != nil {
				return err
			}
		case "DATA":
			if err := smtp.PrintfLine("354 input"); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, smtp.DotReader()); err != nil {
				return err
			}
			if err := beforeReply(); err != nil {
				return err
			}
			if reply == "" {
				return nil
			}
			return smtp.PrintfLine("%s", reply)
		default:
			return errors.New("unexpected SMTP command")
		}
	}
}

func TestMailShowsSummaryScopeWithoutChangingReport(t *testing.T) {
	const original = "# 合成报告\n\n## 摘要\n\n示例\n\n## 单集清单\n\n最后一集"
	r := models.Report{Content: original, LLMSummary: "示例", LLMSummaryTotal: 79020, LLMSummaryCovered: 20, LLMCoverageLimited: models.CoverageLimitedSampling}
	require.Equal(t, "> 本次摘要采用抽样，仅覆盖 20/79020 集。\n\n"+original, reportMailBody(&r))
	require.Equal(t, original, r.Content)
	r.LLMCoverageLimited = models.CoverageLimitedRejected
	require.Equal(t, "> 本次摘要仅覆盖 20/79020 集。\n\n"+original, reportMailBody(&r))
	r.LLMSummaryCovered = r.LLMSummaryTotal
	require.Equal(t, original, reportMailBody(&r))
	r.LLMSummaryCovered = 0
	r.LLMSummaryTotal = 0
	require.Equal(t, original, reportMailBody(&r))
	r.LLMSummary = ""
	require.Equal(t, original, reportMailBody(&r))
}
