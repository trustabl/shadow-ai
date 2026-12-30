// Package pseudonym takes the names of people, accounts and machines out of a
// report and puts stand-ins in their place.
//
// The run finds, joins and scores with the real values. Then a Replacer writes
// the report again, once, before anything is written, printed or pushed. A
// stand-in is a keyed hash of the value it stands for, so the same person or
// machine has the same stand-in in every source and in every run with that key,
// and nobody without the key can test a guess.
//
// Two rules decide what goes:
//
//   - A field that names a person, an account or a machine is always replaced,
//     whatever is in it. So is every id and hash made from one.
//   - Every other text is searched for the names the run knows from those
//     fields, in the spellings people use: dana.smith, Dana Smith, danaSmith,
//     dsmith. An address goes wherever it stands, and so does a word written as a
//     person's, as in "Kevin's helper".
//
// What stays is what the report is about: products, companies, repos, agents by
// the rest of their names, scores, times and the ids vendors give their apps.
package pseudonym
