// SPDX-License-Identifier: GPL-2.0
/* Trivial module: proves the build/CRC pipeline against the Kobo kernel. */
#include <linux/module.h>
#include <linux/kernel.h>

static int __init hello_init(void)
{
	pr_info("kobo-hello: loaded\n");
	return 0;
}

static void __exit hello_exit(void)
{
	pr_info("kobo-hello: unloaded\n");
}

module_init(hello_init);
module_exit(hello_exit);
MODULE_LICENSE("GPL");
MODULE_DESCRIPTION("module pipeline smoke test");
