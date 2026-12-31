#include "firmware/credentials/attempt_monitor.h"

#include <cstdint>
#include <vector>

#include "pw_unit_test/framework.h"

namespace firmware {
namespace {

class MonitorFakeLog final : public IAttemptLog {
 public:
  void Record(Attempt attempt, AttemptResult result) override {
    records.push_back(result);
    (attempt == Attempt::kEnrolment ? enrolment : connection) = result;
  }
  AttemptResult Last(Attempt attempt) override {
    return attempt == Attempt::kEnrolment ? enrolment : connection;
  }
  AttemptResult enrolment = AttemptResult::kNone;
  AttemptResult connection = AttemptResult::kNone;
  std::vector<AttemptResult> records;
};

bool g_monitor_wifi_up = true;
bool MonitorWifiUp() { return g_monitor_wifi_up; }
constexpr uint32_t kDownMs = ConnectionMonitor::kNoNetworkAfterMs;

TEST(NetworkAwareAttemptLog, UnreachableWithWifiDownIsNoNetwork) {
  MonitorFakeLog inner;
  NetworkAwareAttemptLog log(inner, &MonitorWifiUp);
  g_monitor_wifi_up = false;
  log.Record(Attempt::kEnrolment, AttemptResult::kServerUnreachable);
  EXPECT_TRUE(log.Last(Attempt::kEnrolment) == AttemptResult::kNoNetwork);
  log.Record(Attempt::kConnection, AttemptResult::kCredentialRefused);
  EXPECT_TRUE(inner.connection == AttemptResult::kCredentialRefused);
  g_monitor_wifi_up = true;
  log.Record(Attempt::kConnection, AttemptResult::kServerUnreachable);
  EXPECT_TRUE(inner.connection == AttemptResult::kServerUnreachable);
}

TEST(ConnectionMonitor, RecordsOkOncePerBrokerSession) {
  MonitorFakeLog log;
  ConnectionMonitor monitor(log);
  monitor.Update(0, true, 0, false);
  EXPECT_TRUE(log.records.empty());
  monitor.Update(100, true, 1, false);
  monitor.Update(200, true, 1, false);
  EXPECT_EQ(log.records.size(), 1u);
  EXPECT_TRUE(log.connection == AttemptResult::kOk);
}

TEST(ConnectionMonitor, NoNetworkOnlyAfterSustainedWifiLoss) {
  MonitorFakeLog log;
  ConnectionMonitor monitor(log);
  // Start near the clock wrap.
  const uint32_t t0 = UINT32_MAX - 1000;
  monitor.Update(t0, false, 0, true);
  monitor.Update(t0 + kDownMs - 1, false, 0, true);
  EXPECT_TRUE(log.records.empty());
  monitor.Update(t0 + kDownMs, false, 0, true);
  monitor.Update(t0 + 2 * kDownMs, false, 0, false);
  EXPECT_EQ(log.records.size(), 1u);
  EXPECT_TRUE(log.connection == AttemptResult::kNoNetwork);
}

TEST(ConnectionMonitor, BriefDropRestartsTheNoNetworkTimer) {
  MonitorFakeLog log;
  ConnectionMonitor monitor(log);
  monitor.Update(0, false, 0, false);
  monitor.Update(kDownMs - 1, true, 0, false);
  monitor.Update(kDownMs, false, 0, false);
  monitor.Update(2 * kDownMs - 1, false, 0, false);
  EXPECT_TRUE(log.records.empty());
}

TEST(ConnectionMonitor, BrokerBackoffWithWifiUpIsBrokerFailure) {
  MonitorFakeLog log;
  ConnectionMonitor monitor(log);
  monitor.Update(0, true, 0, true);
  monitor.Update(1, true, 0, true);
  EXPECT_EQ(log.records.size(), 1u);
  EXPECT_TRUE(log.connection == AttemptResult::kBrokerFailed);
}

TEST(ConnectionMonitor, BrokerBackoffKeepsCredentialRefused) {
  MonitorFakeLog log;
  log.connection = AttemptResult::kCredentialRefused;
  ConnectionMonitor monitor(log);
  monitor.Update(0, true, 0, true);
  EXPECT_TRUE(log.records.empty());
}

}  // namespace
}  // namespace firmware
