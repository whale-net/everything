"""Asserts the USB flash set offsets match the ESP32 flash target."""

import unittest


class FlashSetLayoutTest(unittest.TestCase):
    @unittest.skip("TODO(testing): assert flash_set.json offsets match the flash target")
    def test_flash_set_offsets_match_flash_target(self):
        self.fail("not implemented")


if __name__ == "__main__":
    unittest.main()
