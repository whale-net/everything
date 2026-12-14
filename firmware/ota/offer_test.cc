#include "firmware/ota/offer.h"

#include "pw_unit_test/framework.h"

namespace firmware::ota {
namespace {

TEST(ParseOffer, ParsesAndUnescapesUrl) {
  ParsedOffer o;
  const char* json =
      "{\"build\":12,\"sha256\":\"ab\",\"size\":4096,"
      "\"url\":\"https:\\/\\/h\\/fw?a=1\\u00" "26b=2\",\"url_expires_at\":9}";
  ASSERT_TRUE(ParseOffer(json, &o));
  EXPECT_EQ(o.build, 12u);
  EXPECT_EQ(o.size, 4096u);
  EXPECT_STREQ(o.url, "https://h/fw?a=1&b=2");
}

TEST(ParseOffer, RejectsMissingOrBadFields) {
  ParsedOffer o;
  EXPECT_FALSE(ParseOffer(R"({"size":1,"url":"https://h"})", &o));
  EXPECT_FALSE(ParseOffer(R"({"build":1,"url":"https://h"})", &o));
  EXPECT_FALSE(ParseOffer(R"({"build":1,"size":1})", &o));
  EXPECT_FALSE(ParseOffer(R"({"build":0,"size":1,"url":"u"})", &o));
  // Non-ASCII escape (backslash-u 00e9) is refused.
  EXPECT_FALSE(ParseOffer("{\"build\":1,\"size\":1,\"url\":\"\\u00" "e9\"}", &o));
}

}  // namespace
}  // namespace firmware::ota
