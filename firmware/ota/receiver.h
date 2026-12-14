#pragma once

// Streaming receiver for one signed image: parses the envelope, applies the
// accept/reject policy before any flash write, then writes the payload to the
// inactive slot while hashing it. Platform I/O is injected (host-testable).

#include <cstddef>
#include <cstdint>

#include "firmware/network/sha256.h"
#include "firmware/ota/envelope.h"
#include "firmware/ota/ota_policy.h"

namespace firmware::ota {

class ISlotWriter {
 public:
  virtual ~ISlotWriter() = default;
  virtual size_t Capacity() = 0;
  virtual bool Begin(uint32_t size) = 0;
  virtual bool Write(const uint8_t* data, size_t n) = 0;
  // Finalises the slot and selects it for next boot.
  virtual bool Commit() = 0;
  virtual void Abort() = 0;
};

class ISignatureVerifier {
 public:
  virtual ~ISignatureVerifier() = default;
  // True if sig verifies over msg under the key slot's public key.
  virtual bool Verify(size_t key_slot, const uint8_t* msg, size_t msg_len,
                      const uint8_t* sig, size_t sig_len) = 0;
};

inline constexpr size_t kProdKeySlots = 2;
inline constexpr size_t kDevSlot = 2;

class Receiver {
 public:
  enum class State : uint8_t { kHeader, kPayload, kDone, kRejected };

  Receiver(const BoardState& board, ISlotWriter* slot, ISignatureVerifier* verifier,
           uint32_t offered_build, uint32_t offered_size)
      : board_(board), slot_(slot), verifier_(verifier),
        offered_build_(offered_build), offered_size_(offered_size) {}

  // Feeds downloaded bytes. Returns false once rejected (see verdict()).
  bool Feed(const uint8_t* data, size_t n);
  // Call at end of stream. True iff a full verified image was committed.
  bool Finish();

  // Drops a partial transfer (transport failure) without a verdict.
  void Cancel();

  State state() const { return state_; }
  Verdict verdict() const { return verdict_; }
  const Envelope& envelope() const { return env_; }

 private:
  bool Reject(Verdict v);
  bool OnHeader();
  bool VerifySignature();

  BoardState board_;
  ISlotWriter* slot_;
  ISignatureVerifier* verifier_;
  uint32_t offered_build_;
  uint32_t offered_size_;
  State state_ = State::kHeader;
  Verdict verdict_ = Verdict::kAccept;
  uint8_t hdr_[kHeaderSize] = {};
  size_t hdr_fill_ = 0;
  Envelope env_;
  uint32_t received_ = 0;
  network::Sha256 hash_;
};

}  // namespace firmware::ota
