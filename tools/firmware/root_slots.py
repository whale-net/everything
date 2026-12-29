#!/usr/bin/env python3
"""The two trusted TLS root slots: generate trust_anchors.cc, guard rotations.

  root_slots.py gen SLOT_A.pem SLOT_B.pem OUT.cc
  root_slots.py check-rotation --cli APP_REGISTRY --app DOMAIN/NAME --build N

A slot file is a "Name: <label>" line followed by exactly one PEM certificate.
"""
