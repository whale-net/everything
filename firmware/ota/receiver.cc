#include "firmware/ota/receiver.h"

#include <cstring>

namespace firmware::ota {

bool Receiver::Reject(Verdict v) {
  if (state_ == State::kPayload) slot_->Abort();
  state_ = State::kRejected;
  verdict_ = v;
  return false;
}

bool Receiver::VerifySignature() {
  // Prod images use the two prod slots; dev images only the dev slot.
  if (env_.channel == Channel::kProd) {
    for (size_t s = 0; s < kProdKeySlots; ++s) {
      if (verifier_->Verify(s, hdr_, kSignedLen, env_.sig, env_.sig_len)) return true;
    }
    return false;
  }
  return verifier_->Verify(kDevSlot, hdr_, kSignedLen, env_.sig, env_.sig_len);
}

bool Receiver::OnHeader() {
  if (!ParseHeader(hdr_, &env_)) return Reject(Verdict::kBadSignature);
  Offer offer;
  offer.hardware_target = env_.hardware_target;
  offer.channel = env_.channel;
  offer.build_number = env_.build;
  // Signature is only checked for a channel the board honours.
  bool channel_ok = env_.channel == Channel::kProd || board_.dev_ota;
  offer.signature_ok = channel_ok && VerifySignature();
  offer.size_digest_ok = true;
  Verdict v = Evaluate(board_, offer);
  if (v != Verdict::kAccept) return Reject(v);
  // Declared size must match the offer and fit the slot.
  if (env_.size == 0 || env_.size != offered_size_ || env_.build != offered_build_ ||
      env_.size > slot_->Capacity()) {
    return Reject(Verdict::kSizeOrDigestMismatch);
  }
  if (!slot_->Begin(env_.size)) return Reject(Verdict::kSizeOrDigestMismatch);
  state_ = State::kPayload;
  return true;
}

bool Receiver::Feed(const uint8_t* data, size_t n) {
  while (n > 0) {
    if (state_ == State::kRejected || state_ == State::kDone) {
      return state_ != State::kRejected;
    }
    if (state_ == State::kHeader) {
      size_t take = kHeaderSize - hdr_fill_;
      if (take > n) take = n;
      std::memcpy(hdr_ + hdr_fill_, data, take);
      hdr_fill_ += take;
      data += take;
      n -= take;
      if (hdr_fill_ == kHeaderSize && !OnHeader()) return false;
      continue;
    }
    // Payload: anything past the declared size is a size mismatch.
    size_t room = env_.size - received_;
    if (n > room) return Reject(Verdict::kSizeOrDigestMismatch);
    if (!slot_->Write(data, n)) return Reject(Verdict::kSizeOrDigestMismatch);
    hash_.Update(data, n);
    received_ += static_cast<uint32_t>(n);
    data += n;
    n = 0;
    if (received_ == env_.size) state_ = State::kDone;
  }
  return state_ != State::kRejected;
}

void Receiver::Cancel() {
  if (state_ == State::kPayload || state_ == State::kDone) slot_->Abort();
}

bool Receiver::Finish() {
  if (state_ == State::kRejected) return false;
  if (state_ != State::kDone) return Reject(Verdict::kSizeOrDigestMismatch);
  uint8_t digest[32];
  hash_.Final(digest);
  if (std::memcmp(digest, env_.sha256, 32) != 0) {
    state_ = State::kPayload;  // slot is open; Reject aborts it
    return Reject(Verdict::kSizeOrDigestMismatch);
  }
  if (!slot_->Commit()) {
    state_ = State::kPayload;
    return Reject(Verdict::kSizeOrDigestMismatch);
  }
  return true;
}

}  // namespace firmware::ota
