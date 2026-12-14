import { lx } from 'prototypey';

// Building blocks used across kakuna's lexicons. Not a lexicon itself.

export const did = () =>
	lx.string({ required: true, format: 'did', description: 'The account signed in on this device.' });

// Every change to an account's sign-in methods carries these.
export const changeFields = {
	did: did(),
	password: lx.string({ required: true, minLength: 1, maxLength: 512, description: "The account's password." }),
	currentCode: lx.string({
		maxLength: 64,
		description:
			'A code from a current sign-in method: an authenticator app, a YubiKey or a backup code. Accounts that sign in with emailed codes send the code from requestTwoFactorEmail. Required once the account has any second factor.',
	}),
};

export const changeErrors = [
	{ name: 'InvalidPassword' },
	{ name: 'CodeRequired' },
	{ name: 'InvalidCode' },
	{ name: 'ExpiredCode' },
	{ name: 'RateLimitExceeded', description: 'Too many incorrect codes. Codes are refused for 15 minutes.' },
	{ name: 'YubicoUnavailable', description: 'Yubico could not check a YubiKey code.' },
];

export const empty = { encoding: 'application/json', schema: lx.object({}) };
